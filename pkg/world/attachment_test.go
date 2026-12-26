package world

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/VaalaCat/openvaala/pkg/worldserver"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gin-gonic/gin"
)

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
		endpoint, err := worldpeer.GetWorldSocketURL(base, "/world/v1/relay/dial")
		if err != nil {
			return false
		}
		socket, err := worldpeer.DialChannelSocket(ctx, endpoint+"?target="+base64.RawURLEncoding.EncodeToString(target))
		if err != nil {
			return false
		}
		ch, err := worldpeer.DialSecureChannel(ctx, &worldpeer.WebSocketFrames{Conn: socket}, nil, target, worldpeer.ChannelPurposeRPC)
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
