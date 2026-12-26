package envdlink

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/stretchr/testify/require"
)

// TestEnvdPreviewRejectsUnissuedDesktop 验证令牌不能给自己登记不存在的桌面。
func TestEnvdPreviewRejectsUnissuedDesktop(t *testing.T) {
	for _, name := range []string{"unissued"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			machines := NewEnvdConnections()
			machines.SetEnvdConnections([]EnvdConnectionConfig{{ExecutorID: "machine", Token: "test", Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityDesktop}}})
			machine, ok := machines.GetConnection("machine")
			require.True(t, ok)
			server, client := memoryPair()
			defer client.Close()
			done := make(chan error, 1)
			go func() { done <- machine.Run(ctx, server, "test", nil) }()
			hello, err := json.Marshal(Hello{ProtocolVersion: ProtocolVersion, DesktopID: name})
			require.NoError(t, err)
			require.NoError(t, client.WriteMessage(ctx, hello))
			packet, err := client.ReadMessage(ctx)
			require.NoError(t, err)
			var reply HelloReply
			require.NoError(t, json.Unmarshal(packet, &reply))
			require.Equal(t, "desktop_unavailable", reply.Error.Code)
			require.Error(t, <-done)
		})
	}
}

// TestEnvdConnectionReconnect 验证重复连接、配置重载和撤销的表现。
func TestEnvdConnectionReconnect(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		resume, reload, revoke, changeKeep bool
	}{
		{name: "replace transport", resume: true},
		{name: "reject another machine"},
		{name: "keep on reload", reload: true},
		{name: "disconnect on deletion", revoke: true},
		{name: "reconnect on keep change", changeKeep: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				registry := NewEnvdConnections()
				config := EnvdConnectionConfig{ExecutorID: "machine", Token: "test", OfflineWait: time.Second, OfflineKeep: time.Minute}
				registry.SetEnvdConnections([]EnvdConnectionConfig{config})
				connection, ok := registry.GetConnectionByToken(config.Token)
				require.True(t, ok)
				hello := Hello{ProtocolVersion: ProtocolVersion, Machine: defs.EnvdMachineInfo{HomeDirectory: "/home", PathStyle: defs.PathStylePOSIX}}
				open := func() (*memoryConn, <-chan error, HelloReply) {
					a, b := memoryPair()
					done := make(chan error, 1)
					go func() { done <- connection.Run(ctx, a, config.Token, nil) }()
					data, _ := json.Marshal(hello)
					require.NoError(t, b.WriteMessage(ctx, data))
					data, err := b.ReadMessage(ctx)
					require.NoError(t, err)
					var reply HelloReply
					require.NoError(t, json.Unmarshal(data, &reply))
					return b, done, reply
				}
				old, oldDone, initial := open()
				defer old.Close()
				require.NotEmpty(t, initial.LinkID)
				synctest.Wait()
				before, _ := connection.GetStatus()
				require.Equal(t, defs.EnvdOnline, before)
				switch {
				case tc.changeKeep:
					config.OfflineKeep = 2 * time.Minute
					registry.SetEnvdConnections([]EnvdConnectionConfig{config})
					synctest.Wait()
					select {
					case <-oldDone:
					default:
						t.Fatal("old transport was not disconnected after offline keep changed")
					}
					hello.LinkID = initial.LinkID
					fresh, _, reply := open()
					defer fresh.Close()
					require.Equal(t, initial.LinkID, reply.LinkID)
					require.Equal(t, config.OfflineKeep, reply.OfflineKeep)
					synctest.Wait()
				case tc.reload:
					registry.SetEnvdConnections([]EnvdConnectionConfig{config})
				case tc.revoke:
					registry.SetEnvdConnections(nil)
					_, ok := registry.GetConnectionByToken(config.Token)
					require.False(t, ok)
					<-oldDone
					status, _ := connection.GetStatus()
					require.Equal(t, defs.EnvdOffline, status)
					return
				default:
					if tc.resume {
						hello.LinkID = initial.LinkID
					}
					fresh, freshDone, reply := open()
					defer fresh.Close()
					if tc.resume {
						require.Equal(t, initial.LinkID, reply.LinkID)
						<-oldDone
					} else {
						require.Equal(t, "already_connected", reply.Error.Code)
						require.Equal(t, "machine", reply.Error.ExecutorID)
						<-freshDone
					}
				}
				status, _ := connection.GetStatus()
				require.Equal(t, defs.EnvdOnline, status)
			})
		})
	}
}

// TestEnvdConnectionHandshakeIsolation 验证没有读握手回复的机器不会挡住其他机器认证和配置重载。
func TestEnvdConnectionHandshakeIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		connections := NewEnvdConnections()
		configs := []EnvdConnectionConfig{{ExecutorID: "a", Token: "a"}, {ExecutorID: "b", Token: "b"}}
		connections.SetEnvdConnections(configs)
		a, _ := connections.GetConnection("a")
		server, machine := memoryPair()
		defer machine.Close()
		writing, resume := make(chan struct{}), make(chan struct{})
		server.before = func(ctx context.Context, _ *memoryPacket) error { close(writing); <-resume; return context.Canceled }
		t.Cleanup(func() { close(resume) })
		go func() { _ = a.Run(t.Context(), server, "a", nil) }()
		packet, _ := json.Marshal(Hello{ProtocolVersion: ProtocolVersion, Machine: defs.EnvdMachineInfo{PathStyle: defs.PathStylePOSIX, HomeDirectory: "/home"}})
		require.NoError(t, machine.WriteMessage(t.Context(), packet))
		<-writing
		completed := make(chan struct{})
		go func() {
			defer close(completed)
			connections.SetEnvdConnections(configs)
			connections.GetConnectionByToken("b")
			connections.GetConnection("b")
		}()
		synctest.Wait()
		select {
		case <-completed:
		default:
			t.Error("machine handshake blocked unrelated configuration and authentication")
		}
	})
}

// TestEnvdConnectionLostResults 验证未发请求不丢，已发无回复不重做，旧命令流收到终态。
func TestEnvdConnectionLostResults(t *testing.T) {
	for _, tc := range []struct {
		name      string
		elapsed   time.Duration
		wantError string
	}{
		{"restart", 0, "openvaala-envd on home-pc restarted; its commands were stopped"},
		{"retention expired", 30 * time.Minute, "home-pc stayed offline for 30m; its commands were stopped"},
		{"two-hour sleep", 2 * time.Hour, "home-pc stayed offline for 30m; its commands were stopped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// 1. 机器收到启动请求，但先不发送结果。
				ctx := t.Context()
				connections := NewEnvdConnections()
				connections.SetEnvdConnections([]EnvdConnectionConfig{{ExecutorID: "home-pc", Token: "test", OfflineKeep: 30 * time.Minute, OfflineWait: 30 * time.Second}})
				connection, _ := connections.GetConnection("home-pc")
				var helloReply HelloReply
				connect := func(link Link, id string) (Conn, <-chan error) {
					server, machine := memoryPair()
					go func() { _ = connection.Run(ctx, server, "test", nil) }()
					hello, _ := json.Marshal(Hello{ProtocolVersion: ProtocolVersion, LinkID: id, Machine: defs.EnvdMachineInfo{HomeDirectory: "/home", PathStyle: defs.PathStylePOSIX}})
					require.NoError(t, machine.WriteMessage(ctx, hello))
					body, err := machine.ReadMessage(ctx)
					require.NoError(t, err)
					require.NoError(t, json.Unmarshal(body, &helloReply))
					done := make(chan error, 1)
					go func() { done <- link.Run(ctx, machine, 0) }()
					return machine, done
				}
				started := make(chan struct{})
				oldMachine := NewLink(&LinkOpt{Handler: func(ctx context.Context, _ *Request) (*Reply, error) {
					close(started)
					<-ctx.Done()
					return nil, ctx.Err()
				}})
				defer oldMachine.Close(nil)
				transport, done := connect(oldMachine, "")
				originalID := helloReply.LinkID
				lost := make(chan error, 1)
				var stream Stream
				go func() {
					_, err := connection.Call(ctx, func(link Link) *Request {
						stream = link.OpenStream(StreamOpt{IsResumable: true})
						return &Request{Method: "start", Streams: []Stream{stream}}
					})
					lost <- err
				}()
				<-started
				require.NoError(t, transport.Close())
				<-done
				synctest.Wait()

				// 2. 默认等待到期或换链路；新链路不执行旧请求。
				reconnectID := ""
				if tc.elapsed > 0 {
					reconnectID = originalID
					start := time.Now()
					var offline *OfflineError
					require.ErrorAs(t, <-lost, &offline)
					require.True(t, offline.IsSent)
					require.Equal(t, 30*time.Second, time.Since(start))
					require.Equal(t, &defs.ToolError{Code: "outcome_unknown", Message: "home-pc disconnected and no result arrived within 30s. The operation may or may not have run."}, offline.GetToolError())
					time.Sleep(tc.elapsed - time.Since(start))
				}
				queued := make(chan error, 1)
				go func() {
					_, err := connection.Call(ctx, func(Link) *Request { return &Request{Method: "fresh"} })
					queued <- err
				}()
				synctest.Wait()
				methods := make(chan string, 2)
				newMachine := NewLink(&LinkOpt{Handler: func(_ context.Context, request *Request) (*Reply, error) {
					methods <- request.Method
					return &Reply{}, nil
				}})
				defer newMachine.Close(nil)
				newTransport, _ := connect(newMachine, reconnectID)
				defer newTransport.Close()
				require.NotEqual(t, originalID, helloReply.LinkID)
				require.NoError(t, <-queued)
				require.Equal(t, "fresh", <-methods)
				require.Empty(t, methods)
				if tc.elapsed == 0 {
					require.Equal(t, &defs.ToolError{Code: "outcome_unknown", Message: "openvaala-envd on home-pc restarted before a result arrived. The operation may or may not have run."}, defs.NewToolError("test", <-lost))
				}
				_, err := stream.Read(make([]byte, 1))
				require.EqualError(t, err, tc.wantError)
			})
		})
	}
}
