package world

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/VaalaCat/openvaala/pkg/worldserver"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gin-gonic/gin"
)

func TestDialPeerRelayCandidates(t *testing.T) {
	identity := testNodeIdentity(t)
	for _, tc := range []struct {
		name   string
		winner bool
	}{
		{"relay handshake black hole before healthy candidate", true},
		{"all failures report the direct route and relay instances", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			var instances []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/world/v1/relay/instances" {
					_ = json.NewEncoder(w).Encode(worldprotocol.RelayInstancesResult{Instances: instances})
					return
				}
				if !tc.winner {
					http.NotFound(w, r)
					return
				}
				socket, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer socket.CloseNow()
				first := selectRelayInstances(instances, identity.SignPublic)[0]
				if strings.HasSuffix(first, strings.Split(r.URL.Path, "/world/")[0]) {
					close(started)
					for {
						if _, _, err := socket.Read(r.Context()); err != nil {
							return
						}
					}
				}
				accepted, err := AcceptSecureChannel(r.Context(), &directFrameTransport{socket}, identity)
				if err == nil {
					defer accepted.Channel.Close()
					_ = accepted.Channel.WriteMessage(r.Context(), []byte("winner"))
				}
			}))
			defer server.Close()
			instances = []string{server.URL + "/a", server.URL + "/b"}
			entries := worldprotocol.PeerEntries{Relays: []string{server.URL}}
			if !tc.winner {
				entries.DirectURLs = []string{server.URL + "/direct"}
			}
			ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
			defer stop()
			ch, route, err := new(PeerDialer).DialPeer(ctx, RemoteAccessTarget{Name: "test peer", PublicKey: identity.SignPublic, Entries: entries}, nil, ChannelPurposeRPC)
			if !tc.winner {
				if ErrorCode(err) != "world_target_unreachable" {
					t.Fatalf("dial = %v", err)
				}
				var dialErr *PeerDialError
				if !errors.As(err, &dialErr) || len(dialErr.Failures) != 3 {
					t.Fatalf("want three structured failures: %v", err)
				}
				for _, failure := range dialErr.Failures {
					if failure.Host != strings.TrimPrefix(server.URL, "http://") || failure.Err == nil {
						t.Fatalf("incorrect route details: %+v", failure)
					}
				}
				for _, address := range append(entries.DirectURLs, instances...) {
					if !strings.Contains(err.Error(), address) {
						t.Fatalf("dial error missing route %s: %v", address, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer ch.Close()
			select {
			case <-started:
			default:
				t.Fatal("first relay did not start")
			}
			want := selectRelayInstances(instances, identity.SignPublic)[1]
			frame, err := ch.ReadMessage(ctx)
			if route.URL != want || route.RelayEntry != server.URL || string(frame) != "winner" || err != nil {
				t.Fatalf("dial = %+v, %q, %v; want %s", route, frame, err, want)
			}
		})
	}
}

func TestRelayAttachmentHeartbeat(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stalled bool
	}{
		{"responsive relay stays attached", false},
		{"silent relay is replaced", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			interval, timeout := relayAttachPingInterval, relayAttachPingTimeout
			relayAttachPingInterval, relayAttachPingTimeout = 30*time.Millisecond, 60*time.Millisecond
			t.Cleanup(func() { relayAttachPingInterval, relayAttachPingTimeout = interval, timeout })
			ctx, stop := context.WithCancel(t.Context())
			var attachments atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/world/v1/relay/attach" {
					http.NotFound(w, r)
					return
				}
				number := attachments.Add(1)
				socket, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer socket.CloseNow()
				if writeControl(ctx, socket, worldprotocol.ControlTypeChallenge, worldprotocol.ChallengeMessage{Challenge: make([]byte, 32)}) != nil {
					return
				}
				var proof worldprotocol.ControlEnvelope
				if wsjson.Read(ctx, socket, &proof) != nil || writeControl(ctx, socket, worldprotocol.ControlTypeRelayAttached, nil) != nil {
					return
				}
				if number == 1 && tc.stalled {
					<-ctx.Done()
					return
				}
				<-socket.CloseRead(ctx).Done()
			}))
			updates := make(chan RelayEvent, 8)
			identity := testNodeIdentity(t)
			done := make(chan struct{})
			go func() { defer close(done); RunRelayAttachments(ctx, server.URL, identity, updates) }()
			defer func() { stop(); <-done; server.Close() }()
			expect := func(attached bool) {
				select {
				case event := <-updates:
					if event != (RelayAttachmentChanged{server.URL, attached}) {
						t.Fatalf("attachment update = %+v, want connected=%v", event, attached)
					}
				case <-time.After(3 * time.Second):
					t.Fatalf("no attachment update, want connected=%v", attached)
				}
			}
			expect(true)
			if tc.stalled {
				expect(false)
				expect(true)
			} else {
				select {
				case event := <-updates:
					t.Fatalf("unexpected attachment update: %+v", event)
				case <-time.After(200 * time.Millisecond):
				}
			}
		})
	}
}

func TestDialPeerHandshakeBudget(t *testing.T) {
	peer := testNodeIdentity(t)
	for _, tc := range []struct {
		name     string
		budget   time.Duration
		fallback bool
	}{
		{"relay wins before black-holed direct expires", 1900 * time.Millisecond, true}, {"caller cancellation", 100 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var direct, relay atomic.Int32
			stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				direct.Add(1)
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				if r.URL.Query().Get("purpose") != "rpc" || r.URL.Query().Get("target") == "" {
					t.Error("missing direct routing hints")
				}
				for {
					if _, _, err := conn.Read(r.Context()); err != nil {
						return
					}
				}
			}))
			t.Cleanup(stall.Close)
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/world/v1/relay/dial" {
					http.NotFound(w, r)
					return
				}
				relay.Add(1)
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				accepted, err := AcceptSecureChannel(r.Context(), &directFrameTransport{conn}, peer)
				if err != nil {
					return
				}
				defer accepted.Channel.Close()
				_ = accepted.Channel.WriteMessage(r.Context(), []byte("ready"))
			}))
			t.Cleanup(endpoint.Close)
			ctx, cancel := context.WithTimeout(t.Context(), tc.budget)
			defer cancel()
			ch, route, err := new(PeerDialer).DialPeer(ctx, RemoteAccessTarget{Name: "bob@home", PublicKey: peer.SignPublic, Entries: worldprotocol.PeerEntries{DirectURLs: []string{stall.URL}, Relays: []string{endpoint.URL}}}, nil, ChannelPurposeRPC)
			if !tc.fallback {
				if !errors.Is(err, context.DeadlineExceeded) || relay.Load() != 0 || route != (PeerRoute{}) {
					t.Fatalf("dial=%v relays=%d route=%+v", err, relay.Load(), route)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer ch.Close()
			if route != (PeerRoute{URL: endpoint.URL, RelayEntry: endpoint.URL}) {
				t.Fatalf("route = %+v, want relay %q", route, endpoint.URL)
			}
			got, err := ch.ReadMessage(ctx)
			if err != nil || string(got) != "ready" || direct.Load() == 0 || relay.Load() != 1 {
				t.Fatalf("got=%q direct=%d relay=%d, %v", got, direct.Load(), relay.Load(), err)
			}
		})
	}
}

func TestDialPeerCachesFailedRelayInstances(t *testing.T) {
	peer := testNodeIdentity(t)
	var lookups atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/world/v1/relay/instances":
			lookups.Add(1)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "/world/v1/relay/dial":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			accepted, err := AcceptSecureChannel(r.Context(), &directFrameTransport{conn}, peer)
			if err != nil {
				return
			}
			defer accepted.Channel.Close()
			_ = accepted.Channel.WriteMessage(r.Context(), []byte("ready"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(endpoint.Close)
	dialer := new(PeerDialer)
	for range 2 {
		ch, _, err := dialer.DialPeer(t.Context(), RemoteAccessTarget{Name: "bob@home", PublicKey: peer.SignPublic, Entries: worldprotocol.PeerEntries{Relays: []string{endpoint.URL}}}, nil, ChannelPurposeRPC)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ch.ReadMessage(t.Context())
		ch.Close()
		if err != nil || string(got) != "ready" {
			t.Fatalf("got=%q, %v", got, err)
		}
	}
	if lookups.Load() != 1 {
		t.Fatalf("instance lookups=%d, want 1", lookups.Load())
	}
}

func TestGetRelayInstances(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       []string
	}{
		{"published", `{"instances":["wss://one.test","ws://two.test/base"]}`, 200, []string{"wss://one.test", "ws://two.test/base"}},
		{"single", `{"instances":[]}`, 200, nil},
		{"unpublished", "404", 404, nil},
		{"timeout", "", 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/prefix/world/v1/relay/instances" || r.Method != http.MethodGet {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				if tc.status == 0 {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer s.Close()
			got, err := getRelayInstances(t.Context(), "ws"+strings.TrimPrefix(s.URL, "http")+"/prefix")
			if tc.status == 0 {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("timeout: %v", err)
				}
			} else if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("instances=%v, err=%v", got, err)
			}
		})
	}
}

// TestRelayAttachmentRefresh 验证重连时保留旧挂靠，收到新实例的挂靠确认后才切换。
func TestRelayAttachmentRefresh(t *testing.T) {
	f := newTestFederation(t, "off")
	instances := make([]string, 3)
	cancelRelay := make([]context.CancelFunc, len(instances))
	replacing := make(chan struct{})
	allowAttach := make(chan struct{})
	for i := range instances {
		relay := worldserver.NewRelay(nil)
		router := gin.New()
		relay.RegisterRoutes(router)
		var started sync.Once
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if i == 2 && r.URL.Path == "/world/v1/relay/attach" {
				started.Do(func() { close(replacing) })
				select {
				case <-allowAttach:
				case <-r.Context().Done():
					return
				}
			}
			router.ServeHTTP(w, r)
		}))
		t.Cleanup(s.Close)
		instances[i] = "ws" + strings.TrimPrefix(s.URL, "http")
		ctx, cancel := context.WithCancel(t.Context())
		cancelRelay[i] = cancel
		done := make(chan struct{})
		go func() { defer close(done); _ = relay.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
	}
	var published atomic.Pointer[[]string]
	discoveryFailed := make(chan struct{}, 1)
	initial := instances[:2]
	published.Store(&initial)
	entry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/world/v1/relay/instances" {
			http.NotFound(w, r)
			return
		}
		if list := published.Load(); list != nil {
			_ = json.NewEncoder(w).Encode(worldprotocol.RelayInstancesResult{Instances: *list})
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
			select {
			case discoveryFailed <- struct{}{}:
			default:
			}
		}
	}))
	t.Cleanup(entry.Close)
	node := f.node(t, "receiver", "", entry.URL)
	node.start(t)
	target := node.opt.Identity.SignPublic
	probe := func(base string) bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		ch, err := dialPeerChannel(ctx, base, "/world/v1/relay/dial", "target="+base64.RawURLEncoding.EncodeToString(target), nil, target, ChannelPurposeRPC)
		if err != nil {
			return false
		}
		ch.Close()
		return true
	}
	awaitWorld(t, func() bool { return probe(instances[0]) && probe(instances[1]) })
	// 查询暂时失败，另一个旧实例仍可配对。重试发现新列表时暂缓它的挂靠。
	published.Store(nil)
	cancelRelay[0]()
	select {
	case <-discoveryFailed:
	case <-time.After(8 * time.Second):
		t.Fatal("reconnection did not refresh the instance list")
	}
	awaitWorld(t, func() bool { return !probe(instances[0]) && probe(instances[1]) })
	next := instances[2:]
	published.Store(&next)
	select {
	case <-replacing:
	case <-time.After(8 * time.Second):
		t.Fatal("new instance did not receive attach")
	}
	if !probe(instances[1]) {
		t.Fatal("previous attachment closed before replacement")
	}
	close(allowAttach)
	awaitWorld(t, func() bool { return probe(instances[2]) && !probe(instances[1]) })
}
