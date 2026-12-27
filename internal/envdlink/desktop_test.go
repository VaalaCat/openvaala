package envdlink

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/stretchr/testify/require"
)

// TestEnvdDesktopPreviewHandoff 验证小图到达 App，接管同一槽时回报累计收到数。
func TestEnvdDesktopPreviewHandoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	issued := make(chan string, 1)
	machine, other := connectDesktopTestMachine(t, ctx, "", func(ctx context.Context, req *Request) (*Reply, error) {
		var params DesktopRequest
		_ = json.Unmarshal(req.Params, &params)
		issued <- params.DesktopID
		<-ctx.Done()
		return nil, ctx.Err()
	})
	stream, client := net.Pipe()
	defer client.Close()
	preview := desktopwire.NewPreviewSender(ctx)
	pictures := make(chan []byte, 2)
	go preview.NewConnection(ctx, func(data []byte) bool { pictures <- data; return true }).Run()
	_, _, err := preview.TakeSendCredits(ctx)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- machine.RunDesktop(ctx, 1, stream, preview) }()
	id := <-issued
	open := func(machine EnvdConnection, token string, slot uint8) (*memoryConn, HelloReply) {
		server, dialer := memoryPair()
		t.Cleanup(func() { _ = dialer.Close() })
		go machine.Run(ctx, server, token, nil)
		wire, _ := json.Marshal(Hello{ProtocolVersion: ProtocolVersion, DesktopID: id, PreviewLane: slot})
		require.NoError(t, dialer.WriteMessage(ctx, wire))
		packet, err := dialer.ReadMessage(ctx)
		require.NoError(t, err)
		var reply HelloReply
		require.NoError(t, json.Unmarshal(packet, &reply))
		return dialer, reply
	}
	_, wrong := open(other, "other", 0)
	require.Equal(t, "desktop_unavailable", wrong.Error.Code)
	first, reply := open(machine, "test", 0)
	require.Nil(t, reply.Error)
	require.Zero(t, reply.Received)
	require.NoError(t, first.WriteMessage(ctx, []byte{7}))
	require.Equal(t, []byte{7}, <-pictures)
	_, next := open(machine, "test", 0)
	require.Nil(t, next.Error)
	require.Equal(t, uint64(1), next.Received)
	_, untouched := open(machine, "test", 1)
	require.Zero(t, untouched.Received)
	require.NoError(t, client.Close())
	require.Error(t, <-done)
	_, closed := open(machine, "test", 0)
	require.Equal(t, "desktop_unavailable", closed.Error.Code)
}

func connectDesktopTestMachine(t *testing.T, ctx context.Context, version string, handler func(context.Context, *Request) (*Reply, error)) (EnvdConnection, EnvdConnection) {
	t.Helper()
	machines := NewEnvdConnections()
	machines.SetEnvdConnections([]EnvdConnectionConfig{{ExecutorID: "machine", Token: "test", Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityDesktop}}, {ExecutorID: "other", Token: "other"}})
	machine, _ := machines.GetConnection("machine")
	other, _ := machines.GetConnection("other")
	server, dialer := memoryPair()
	go machine.Run(ctx, server, "test", nil)
	hello, _ := json.Marshal(Hello{ProtocolVersion: ProtocolVersion, BuildVersion: version, Machine: defs.EnvdMachineInfo{HomeDirectory: "/home", PathStyle: defs.PathStylePOSIX}})
	require.NoError(t, dialer.WriteMessage(ctx, hello))
	_, err := dialer.ReadMessage(ctx)
	require.NoError(t, err)
	link := NewLink(&LinkOpt{Handler: handler})
	t.Cleanup(func() { _ = dialer.Close(); link.Close(context.Canceled) })
	go link.Run(ctx, dialer, 0)
	require.Eventually(t, func() bool { status, _ := machine.GetStatus(); return status == defs.EnvdOnline }, time.Second, time.Millisecond)
	return machine, other
}

// TestEnvdDesktopInstallCommand 检查机器回来的错误只保留本项目已知的安装命令。
func TestEnvdDesktopInstallCommand(t *testing.T) {
	for _, tc := range []struct {
		code           desktopwire.DesktopErrorCode
		supplied, want string
	}{
		{desktopwire.DesktopErrorEnvironmentMissing, "not a built-in installation command", ""},
		{desktopwire.DesktopErrorEnvdMissing, "not a built-in installation command", defs.GetEnvdInstallCommand(defs.GetBuildVersion())},
		{desktopwire.DesktopErrorConnectFailed, "not a built-in installation command", ""},
	} {
		t.Run(string(tc.code), func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
			defer stop()
			machine, _ := connectDesktopTestMachine(t, ctx, "", func(_ context.Context, req *Request) (*Reply, error) {
				_ = req.Streams[0].CloseWrite()
				body, _ := json.Marshal(desktopwire.DesktopError{Code: tc.code, Message: "capture failed", InstallCommand: tc.supplied})
				return &Reply{Body: body}, nil
			})
			stream, client := net.Pipe()
			defer client.Close()
			err := machine.RunDesktop(ctx, 1, stream, nil)
			var desktopErr *desktopwire.DesktopError
			require.ErrorAs(t, err, &desktopErr)
			require.Equal(t, tc.code, desktopErr.Code)
			require.Equal(t, tc.want, desktopErr.InstallCommand)
		})
	}
}

type desktopVersionTestStream struct {
	net.Conn
	version, path string
	reports       int
}

func (s *desktopVersionTestStream) ReportDesktopHostVersion(version, path string) {
	s.version, s.path = version, path
	s.reports++
}

func TestEnvdDesktopHostVersion(t *testing.T) {
	for _, version := range []string{"", "v0.11.5"} {
		t.Run(version, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			machine, _ := connectDesktopTestMachine(t, ctx, version, func(_ context.Context, req *Request) (*Reply, error) {
				_ = req.Streams[0].CloseWrite()
				return &Reply{}, nil
			})
			stream, client := net.Pipe()
			defer client.Close()
			app := &desktopVersionTestStream{Conn: stream}
			require.NoError(t, machine.RunDesktop(ctx, 1, app, nil))
			require.Equal(t, 1, app.reports)
			require.Equal(t, version, app.version)
			require.Empty(t, app.path)
		})
	}
}
