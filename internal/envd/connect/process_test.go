//go:build linux || darwin

package connect

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/stretchr/testify/require"
)

// TestEnvdStartErrorAfterReconnect 验证启动失败的错误在调用超时和续接后仍能从 Process.Wait 取回。
func TestEnvdStartErrorAfterReconnect(t *testing.T) {
	root := t.TempDir()
	local, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(root))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	connections := envdlink.NewEnvdConnections()
	config := envdlink.EnvdConnectionConfig{ExecutorID: "machine", Token: "test-token", OfflineKeep: time.Minute, OfflineWait: 20 * time.Millisecond}
	connections.SetEnvdConnections([]envdlink.EnvdConnectionConfig{config})
	defer connections.SetEnvdConnections(nil)
	server, _ := connections.GetConnection(config.ExecutorID)
	session := &envdSession{ctx: ctx, cancel: cancel, processes: make(map[string]*envdCommand)}
	session.link = envdlink.NewLink(&envdlink.LinkOpt{Handler: session.handleRequest})
	defer session.close(context.Canceled)
	machine := defs.EnvdMachineInfo{PathStyle: local.GetPathStyle(), HomeDirectory: root}
	opt := workspace.NewEnvdWorkspaceOpt(root, server)
	opt.Machine = machine
	remote, err := workspace.NewEnvdWorkspace(opt)
	require.NoError(t, err)
	var tasks sync.WaitGroup
	defer func() { cancel(); tasks.Wait() }()
	open := func(linkID string, cut func([]byte) bool) envdlink.HelloReply {
		ab, ba := make(chan envdTestPacket, 32), make(chan envdTestPacket, 32)
		closed, once := make(chan struct{}), &sync.Once{}
		a := &envdTestConnection{in: ab, out: ba, closed: closed, closeOnce: once}
		b := &envdTestConnection{in: ba, out: ab, closed: closed, closeOnce: once, cutWrite: cut}
		tasks.Go(func() { _ = server.Run(ctx, a, config.Token, nil) })
		data, _ := json.Marshal(envdlink.Hello{ProtocolVersion: envdlink.ProtocolVersion, LinkID: linkID, Machine: machine, Received: session.link.GetReceived()})
		require.NoError(t, b.WriteMessage(ctx, data))
		data, err := b.ReadMessage(ctx)
		require.NoError(t, err)
		var reply envdlink.HelloReply
		require.NoError(t, json.Unmarshal(data, &reply))
		require.Nil(t, reply.Error)
		tasks.Go(func() { _ = session.link.Run(ctx, b, reply.Received) })
		return reply
	}
	// 1. 断在 envd 送出第一条 Link 消息之前，启动回复和流错误都没到 serve。
	initial := open("", func(data []byte) bool { return !json.Valid(data) })
	process, err := remote.StartProcess(ctx, &workspace.ProcessRequest{Directory: filepath.Join(root, "missing"), Command: "true"})
	require.NoError(t, err)
	require.NotNil(t, process)
	// 2. 等待超时已经结束的调用从原 Link 恢复，返回机器上的启动错误。
	resumed := open(initial.LinkID, nil)
	require.Equal(t, initial.LinkID, resumed.LinkID)
	done := make(chan error, 1)
	go func() { _, err := process.Wait(); done <- err }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, fs.ErrNotExist)
	case <-ctx.Done():
		t.Fatal("process did not report its startup failure after reconnect")
	}
}

// TestEnvdProcessIO 验证输出阻塞时不截断尾部，不读取 stdin 的进程也能退出。
func TestEnvdProcessIO(t *testing.T) {
	for _, tc := range []struct {
		name       string
		tty, stdin bool
	}{{"stdout", false, false}, {"terminal", true, false}, {"stdin", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			remote := newEnvdTestWorkspace(t, root, false, 0)
			request := &workspace.ProcessRequest{Directory: root, TTY: tc.tty}
			if tc.stdin {
				reader, writer := io.Pipe()
				defer writer.Close()
				request.Stdin = reader
				request.Command = "true"
			} else {
				request.Command = "head -c 1048576 /dev/zero; sleep .15; printf A; sleep .15; head -c 4096 /dev/zero; touch exited"
				blocked := &envdBlockedOutput{release: make(chan struct{})}
				request.Stdout = blocked
				defer func() {
					select {
					case <-blocked.release:
					default:
						close(blocked.release)
					}
				}()
			}
			process, err := remote.StartProcess(t.Context(), request)
			require.NoError(t, err)
			if blocked, ok := request.Stdout.(*envdBlockedOutput); ok {
				require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(root, "exited")); return err == nil }, 2*time.Second, time.Millisecond)
				time.Sleep(1200 * time.Millisecond)
				close(blocked.release)
			}
			done := make(chan error, 1)
			go func() { _, err := process.Wait(); done <- err }()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(450 * time.Millisecond):
				t.Fatal("Wait blocked after the process exited")
			}
			if blocked, ok := request.Stdout.(*envdBlockedOutput); ok {
				require.Equal(t, 1048576+4097, blocked.count)
			}
		})
	}
}

type envdBlockedOutput struct {
	release chan struct{}
	count   int
}

func (b *envdBlockedOutput) Write(data []byte) (int, error) {
	<-b.release
	b.count += len(data)
	return len(data), nil
}

// TestEnvdCancelStartup 验证命令已启动但 serve 还未收到结果时取消，会停止命令。
func TestEnvdCancelStartup(t *testing.T) {
	root := t.TempDir()
	remote := newEnvdTestWorkspace(t, root, false, 250*time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := remote.StartProcess(ctx, &workspace.ProcessRequest{Directory: root, Command: "touch running; sleep .8; touch survived"})
		done <- err
	}()
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(root, "running")); return err == nil }, time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	time.Sleep(time.Second)
	_, err := os.Stat(filepath.Join(root, "survived"))
	require.ErrorIs(t, err, fs.ErrNotExist)
}

// TestEnvdStopDuringProcessStart 在进程创建完成前发出 stop，命令不得继续运行。
func TestEnvdStopDuringProcessStart(t *testing.T) {
	root := t.TempDir()
	local, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(root))
	require.NoError(t, err)
	w := envdDelayedStart{Workspace: local, entered: make(chan struct{}), release: make(chan struct{})}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	s := &envdSession{ctx: ctx, cancel: cancel, processes: make(map[string]*envdCommand)}
	s.link = envdlink.NewLink(nil)
	defer s.close(context.Canceled)
	streams := make([]envdlink.Stream, 3)
	for i := range streams {
		streams[i] = s.link.OpenStream(envdlink.StreamOpt{IsResumable: true})
	}
	done := make(chan error, 1)
	go func() {
		done <- s.startProcess(ctx, w, workspace.EnvdWorkspaceRequest{ProcessID: "startup", Process: &workspace.EnvdProcessRequest{Directory: root, Command: "sleep .1; touch survived"}}, streams)
	}()
	select {
	case <-w.entered:
	case <-ctx.Done():
		t.Fatal("missing process start")
	}
	_, err = s.handleRequest(ctx, &envdlink.Request{Method: "stop", Params: json.RawMessage(`{"process_id":"startup"}`)})
	close(w.release)
	require.NoError(t, err)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("start did not return")
	}
	s.tasks.Wait()
	_, err = os.Stat(filepath.Join(root, "survived"))
	require.ErrorIs(t, err, fs.ErrNotExist)
}

type envdDelayedStart struct {
	workspace.Workspace
	entered, release chan struct{}
}

func (w envdDelayedStart) StartProcess(ctx context.Context, req *workspace.ProcessRequest) (workspace.Process, error) {
	close(w.entered)
	select {
	case <-w.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return w.Workspace.StartProcess(ctx, req)
}
