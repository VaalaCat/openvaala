package runtimeclient

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// heartbeatTestChannel 让测试控制回复到达和一次业务写入结束的时间。
type heartbeatTestChannel struct {
	incoming     chan []byte
	outgoing     chan runtimeprotocol.JSONRPCRequest
	releaseWrite chan struct{}
}

func (s *heartbeatTestChannel) ReadMessage(ctx context.Context) ([]byte, error) {
	select {
	case message := <-s.incoming:
		return message, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *heartbeatTestChannel) WriteMessage(ctx context.Context, payload []byte) error {
	var request runtimeprotocol.JSONRPCRequest
	if err := json.Unmarshal(payload, &request); err != nil {
		return err
	}
	s.outgoing <- request
	if s.releaseWrite != nil && request.Method != runtimeprotocol.PingMethod {
		select {
		case <-s.releaseWrite:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *heartbeatTestChannel) Close() error { return nil }

func TestClientConnectionWorldInitialize(t *testing.T) {
	for _, tc := range []struct {
		name, authReply string
		wantError       error
	}{
		{"authorized", `{"ok":true}`, nil},
		{"unauthorized", `{"error":"unauthorized"}`, ErrUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 对端等收到令牌和 initialize 两帧才发送认证结果。
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			transport := &heartbeatTestChannel{incoming: make(chan []byte), outgoing: make(chan runtimeprotocol.JSONRPCRequest)}
			conn := newClientConnection(ctx, transport, nil)
			peerDone := make(chan [2]string, 1)
			go func() {
				var methods [2]string
				defer func() { peerDone <- methods }()
				var request runtimeprotocol.JSONRPCRequest
				for i := range methods {
					select {
					case request = <-transport.outgoing:
						methods[i] = request.Method
					case <-ctx.Done():
						return
					}
				}
				select {
				case transport.incoming <- []byte(tc.authReply):
				case <-ctx.Done():
					return
				}
				if tc.wantError == nil {
					frame, _ := json.Marshal(runtimeprotocol.JSONRPCMessage{ID: request.ID, Result: runtimeprotocol.InitializeResult{ServerID: "world"}})
					select {
					case transport.incoming <- frame:
					case <-ctx.Done():
					}
				}
			}()
			// 2. 认证失败不等 initialize 回执，成功时交付服务器身份。
			result, err := conn.initialize(ctx, true, "test token")
			cancel()
			methods := <-peerDone
			if methods != ([2]string{"", runtimeprotocol.InitializeMethod}) || !errors.Is(err, tc.wantError) || tc.wantError == nil && result.ServerID != "world" {
				t.Fatalf("sent %v; initialize result=%+v err=%v", methods, result, err)
			}
		})
	}
}

func TestClientConnectionHeartbeat(t *testing.T) {
	for _, tc := range []struct {
		name             string
		unsolicitedReply bool
		cancelWrite      bool
		lateTimer        bool
	}{
		{name: "two unanswered pings disconnect"},
		{name: "any received frame clears first failure", unsolicitedReply: true},
		{name: "write in progress skips timeout and request cancellation keeps connection", cancelWrite: true},
		{name: "late timer does not count as failure", lateTimer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			interval, timeout, late := ConnectionPingInterval, ConnectionPingTimeout, connectionPingLateBy
			ConnectionPingInterval, ConnectionPingTimeout = 25*time.Millisecond, 40*time.Millisecond
			if tc.lateTimer {
				connectionPingLateBy = time.Nanosecond
			}
			t.Cleanup(func() { ConnectionPingInterval, ConnectionPingTimeout, connectionPingLateBy = interval, timeout, late })
			run := func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				transport := &heartbeatTestChannel{make(chan []byte), make(chan runtimeprotocol.JSONRPCRequest, 8), make(chan struct{})}
				connection := newClientConnection(ctx, transport, nil)
				done := make(chan error, 1)
				go func() { done <- connection.Run(); close(done) }()
				defer func() { cancel(); <-done }()
				next := func(method string) runtimeprotocol.JSONRPCRequest {
					select {
					case request := <-transport.outgoing:
						if request.Method != method {
							t.Fatalf("sent %s, want %s", request.Method, method)
						}
						return request
					case err := <-done:
						t.Fatalf("connection ended before %s: %v", method, err)
					case <-ctx.Done():
						t.Fatalf("did not send %s: %v", method, ctx.Err())
					}
					return runtimeprotocol.JSONRPCRequest{}
				}
				next(runtimeprotocol.PingMethod)
				if tc.cancelWrite {
					requestCtx, cancelRequest := context.WithCancel(ctx)
					defer cancelRequest()
					requestDone := make(chan error, 1)
					go func() { requestDone <- connection.call(requestCtx, "test/write", &runtimeprotocol.EmptyParams{}, nil) }()
					next("test/write")
					cancelRequest()
					select {
					case err := <-requestDone:
						if !errors.Is(err, context.Canceled) {
							t.Fatalf("canceled request returned %v", err)
						}
					case <-time.After(ConnectionPingTimeout):
						t.Fatal("request did not return while the socket was still writing")
					}
					time.Sleep(5 * ConnectionPingTimeout)
					close(transport.releaseWrite)
				}
				next(runtimeprotocol.PingMethod)
				if tc.unsolicitedReply {
					transport.incoming <- []byte(`{"id":123,"result":{}}`)
				}
				if tc.unsolicitedReply || tc.cancelWrite || tc.lateTimer {
					next(runtimeprotocol.PingMethod)
				}
				if tc.lateTimer {
					next(runtimeprotocol.PingMethod)
					return
				}
				if tc.unsolicitedReply {
					next(runtimeprotocol.PingMethod)
				}
				if err := <-done; !errors.Is(err, ErrConnectionLost) || !strings.Contains(err.Error(), "heartbeat timed out") {
					t.Fatalf("connection stopped without heartbeat failure: %v", err)
				}
			}
			if tc.lateTimer {
				run(t)
			} else {
				synctest.Test(t, run)
			}
		})
	}
}

// TestClientConnectionHeartbeatTiming 检查首次超时立即复测，收到任意回复后恢复普通空闲计时。
func TestClientConnectionHeartbeatTiming(t *testing.T) {
	for _, tc := range []struct {
		name             string
		pingSeconds      []int
		disconnectSecond int
	}{
		{"black hole", []int{15, 25}, 35},
		{"late reply after retry", []int{15, 25, 40, 50}, 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// 1. 从连接建立起不再发送业务请求，按实际写出的帧核对时刻。
				ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
				transport := &heartbeatTestChannel{incoming: make(chan []byte), outgoing: make(chan runtimeprotocol.JSONRPCRequest, 8)}
				connection := newClientConnection(ctx, transport, nil)
				done := make(chan error, 1)
				startedAt := time.Now()
				go func() { done <- connection.Run(); close(done) }()
				defer func() { cancel(); <-done }()
				for i, second := range tc.pingSeconds {
					select {
					case request := <-transport.outgoing:
						if elapsed := time.Since(startedAt); request.Method != runtimeprotocol.PingMethod || elapsed != time.Duration(second)*time.Second {
							t.Fatalf("sent %s at %s, want ping at %ds", request.Method, elapsed, second)
						}
					case err := <-done:
						t.Fatalf("connection ended before ping at %ds: %v", second, err)
					}
					if i == 1 && len(tc.pingSeconds) > 2 {
						transport.incoming <- []byte(`{"id":123,"result":{}}`)
					}
				}
				// 2. 第二次连续超时才断开。
				if err := <-done; !errors.Is(err, ErrConnectionLost) || time.Since(startedAt) != time.Duration(tc.disconnectSecond)*time.Second {
					t.Fatalf("disconnected at %s: %v, want %ds", time.Since(startedAt), err, tc.disconnectSecond)
				}
			})
		})
	}
}

// TestClientConnectionUpstreamHeartbeat 验证下行持续推送超过一分钟时上行仍按静默间隔发送心跳。
func TestClientConnectionUpstreamHeartbeat(t *testing.T) {
	for _, duration := range []time.Duration{65 * time.Second, 95 * time.Second} {
		t.Run(duration.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				transport := &heartbeatTestChannel{incoming: make(chan []byte), outgoing: make(chan runtimeprotocol.JSONRPCRequest, 8)}
				notifications := make(chan clientLoopInput)
				connection := newClientConnection(ctx, transport, notifications)
				done := make(chan error, 1)
				go func() { done <- connection.Run() }()
				defer func() { cancel(); <-done }()
				// 1. 只推送下行通知，不主动发送业务请求。
				startedAt := time.Now()
				for time.Since(startedAt) < duration {
					time.Sleep(5 * time.Second)
					select {
					case transport.incoming <- []byte(`{"method":"test/push","params":{}}`):
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-connection.closed:
						t.Fatal("connection closed while the server was still pushing")
					}
					<-notifications
				}
				synctest.Wait()
				// 2. 仍在接收推送，且每个上行静默间隔都写出心跳。
				if got, want := len(transport.outgoing), int(duration/ConnectionPingInterval); got != want {
					t.Fatalf("sent %d pings in %s, want %d", got, duration, want)
				}
				for range len(transport.outgoing) {
					if message := <-transport.outgoing; message.Method != runtimeprotocol.PingMethod {
						t.Fatalf("unexpected outgoing method: %s", message.Method)
					}
				}
			})
		})
	}
}
