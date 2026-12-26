//go:build linux || darwin

package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/stretchr/testify/require"
)

type envdTestPacket struct {
	body      []byte
	deliverAt time.Time
}

type envdTestConnection struct {
	in, out   chan envdTestPacket
	closed    chan struct{}
	closeOnce *sync.Once
	latency   time.Duration
	cutWrite  func([]byte) bool
}

func (c *envdTestConnection) ReadMessage(ctx context.Context) ([]byte, error) {
	select {
	case packet := <-c.in:
		timer := time.NewTimer(time.Until(packet.deliverAt))
		defer timer.Stop()
		select {
		case <-timer.C:
			return packet.body, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.closed:
			return nil, io.EOF
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.closed:
		return nil, io.EOF
	}
}

func (c *envdTestConnection) WriteMessage(ctx context.Context, data []byte) error {
	if c.cutWrite != nil && c.cutWrite(data) {
		_ = c.Close()
		return io.EOF
	}
	select {
	case c.out <- envdTestPacket{bytes.Clone(data), time.Now().Add(c.latency)}:
		return nil
	case <-c.closed:
		return io.EOF
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *envdTestConnection) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func newEnvdTestWorkspace(t *testing.T, root string, restricted bool, latency time.Duration) workspace.AppendableWorkspace {
	t.Helper()
	remote, _ := newEnvdTestWorkspaceConnection(t, root, restricted, latency)
	return remote
}

// newEnvdTestWorkspaceConnection 同时交出测试连接配置，供用例模拟配置重载。
func newEnvdTestWorkspaceConnection(t *testing.T, root string, restricted bool, latency time.Duration) (workspace.AppendableWorkspace, envdlink.EnvdConnections) {
	t.Helper()
	// 1. 建立真实 Link 和工作区请求处理，两端之间用可加延迟的内存连接。
	ctx, cancel := context.WithCancel(t.Context())
	connections := envdlink.NewEnvdConnections()
	config := envdlink.EnvdConnectionConfig{ExecutorID: "machine", Token: "machine-token", OfflineKeep: time.Minute, OfflineWait: time.Second, WorkspaceDirectory: root}
	if restricted {
		config.Capabilities = []defs.ExecutorCapability{defs.ExecutorCapabilityFile}
	}
	connections.SetEnvdConnections([]envdlink.EnvdConnectionConfig{config})
	server, _ := connections.GetConnection(config.ExecutorID)
	client := &envdSession{ctx: ctx, cancel: cancel, processes: make(map[string]*envdCommand)}
	client.link = envdlink.NewLink(&envdlink.LinkOpt{Handler: client.handleRequest})
	ab, ba := make(chan envdTestPacket, 32), make(chan envdTestPacket, 32)
	closed, once := make(chan struct{}), &sync.Once{}
	a := &envdTestConnection{in: ab, out: ba, closed: closed, closeOnce: once, latency: latency}
	b := &envdTestConnection{in: ba, out: ab, closed: closed, closeOnce: once, latency: latency}
	var tasks sync.WaitGroup
	tasks.Go(func() { _ = server.Run(ctx, a, config.Token, nil) })
	t.Cleanup(func() {
		cancel()
		b.Close()
		client.close(context.Canceled)
		connections.SetEnvdConnections(nil)
		tasks.Wait()
	})
	machine := defs.EnvdMachineInfo{PathStyle: defs.PathStylePOSIX, HomeDirectory: root}
	data, _ := json.Marshal(envdlink.Hello{ProtocolVersion: envdlink.ProtocolVersion, Machine: machine})
	require.NoError(t, b.WriteMessage(ctx, data))
	data, err := b.ReadMessage(ctx)
	require.NoError(t, err)
	var reply envdlink.HelloReply
	require.NoError(t, json.Unmarshal(data, &reply))
	require.Nil(t, reply.Error)
	tasks.Go(func() { _ = client.link.Run(ctx, b, reply.Received) })
	opt := workspace.NewEnvdWorkspaceOpt(root, server)
	opt.Machine = machine
	remote, err := workspace.NewEnvdWorkspace(opt)
	require.NoError(t, err)
	return remote, connections
}

// TestEnvdWorkspaceFileOnly 检查文件访问只在机器上配置的根内生效。
func TestEnvdWorkspaceFileOnly(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	require.NoError(t, os.Mkdir(root, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "outside"), []byte("outside"), 0600))
	require.NoError(t, os.Symlink(filepath.Join(parent, "outside"), filepath.Join(root, "link")))
	remote := newEnvdTestWorkspace(t, root, true, 0)
	require.NoError(t, remote.WriteFile(t.Context(), "inside", []byte("inside"), 0600, true))
	for _, tc := range []struct {
		path    string
		allowed bool
	}{{"../outside", false}, {filepath.Join(parent, "outside"), false}, {"link", false}, {"inside", true}} {
		t.Run(tc.path, func(t *testing.T) {
			result, readErr := remote.ReadFile(t.Context(), tc.path, 0, 32)
			writer, writeErr := remote.CreateFileWriter(t.Context(), tc.path, 0600)
			if !tc.allowed {
				require.Error(t, readErr)
				require.Error(t, writeErr)
				return
			}
			require.NoError(t, readErr)
			require.Equal(t, "inside", string(result.Content))
			require.NoError(t, writeErr)
			_, err := writer.Write([]byte("changed"))
			require.NoError(t, err)
			require.NoError(t, writer.Close())
		})
	}
	_, err := remote.ReadFile(t.Context(), "missing", 0, 32)
	require.ErrorIs(t, err, fs.ErrNotExist)
	contents, err := os.ReadFile(filepath.Join(parent, "outside"))
	require.NoError(t, err)
	require.Equal(t, "outside", string(contents))
}

// TestEnvdWorkspaceRoundTrips 验证本机执行和文件搜索不把操作拆到多个网络来回。
func TestEnvdWorkspaceRoundTrips(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "one.txt"), []byte("hello envd\n"), 0600))
	remote := newEnvdTestWorkspace(t, root, false, 150*time.Millisecond)
	var command workspace.Process
	for _, tc := range []struct {
		name string
		call func()
	}{
		{"read_file", func() {
			result, err := remote.ReadFile(t.Context(), filepath.Join(root, "one.txt"), 0, 1024)
			require.NoError(t, err)
			require.Equal(t, "hello envd\n", string(result.Content))
		}},
		{"glob", func() {
			result, err := remote.(workspace.Searcher).SearchFiles(t.Context(), workspace.SearchRequest{Glob: "*.txt", Limit: 10})
			require.NoError(t, err)
			require.Equal(t, []string{"one.txt"}, result.Paths)
		}},
		{"grep", func() {
			result, err := remote.(workspace.Searcher).SearchMatches(t.Context(), workspace.SearchRequest{Pattern: "hello", Limit: 10})
			require.NoError(t, err)
			require.Len(t, result.Matches, 1)
		}},
		{"bash_start", func() {
			process, err := remote.StartProcess(t.Context(), &workspace.ProcessRequest{Directory: root, Command: "printf hello"})
			require.NoError(t, err)
			command = process
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := time.Now()
			tc.call()
			elapsed := time.Since(started)
			t.Logf("300 ms RTT: %v", elapsed)
			require.Less(t, elapsed, 600*time.Millisecond)
		})
	}
	code, err := command.Wait()
	require.NoError(t, err)
	require.Zero(t, code)
}

// TestEnvdWorkspaceLargeOutput 验证持续输出的字节全部到达，连接两端不保留已经读走的数据。
func TestEnvdWorkspaceLargeOutput(t *testing.T) {
	root := t.TempDir()
	remote := newEnvdTestWorkspace(t, root, false, 0)
	for _, mb := range []string{"10", "100"} {
		t.Run(mb+"MiB", func(t *testing.T) {
			// 1. 输出写到计数器，在收发期间记录整个测试进程的最大 Go 堆。
			runtime.GC()
			var baseline runtime.MemStats
			runtime.ReadMemStats(&baseline)
			var output envdOutputCounter
			process, err := remote.StartProcess(t.Context(), &workspace.ProcessRequest{
				Directory: root, Program: "dd", Args: []string{"if=/dev/zero", "bs=1048576", "count=" + mb}, Stdout: &output,
			})
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() { _, err := process.Wait(); done <- err }()
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
			peak := baseline.HeapAlloc
			for {
				select {
				case err := <-done:
					require.NoError(t, err)
					want := int64(10 << 20)
					if mb == "100" {
						want = 100 << 20
					}
					require.Equal(t, want, output.bytes.Load())
					t.Logf("%s MiB output, extra Go heap across serve and envd: %.2f MiB", mb, float64(peak-baseline.HeapAlloc)/(1<<20))
					require.Less(t, peak-baseline.HeapAlloc, uint64(32<<20))
					return
				case <-ticker.C:
					var stats runtime.MemStats
					runtime.ReadMemStats(&stats)
					peak = max(peak, stats.HeapAlloc)
				}
			}
		})
	}
}

type envdOutputCounter struct{ bytes atomic.Int64 }

func (c *envdOutputCounter) Write(p []byte) (int, error) {
	c.bytes.Add(int64(len(p)))
	return len(p), nil
}

// TestEnvdWorkspaceLargeResults 检查多帧目录和搜索结果完整返回。
func TestEnvdWorkspaceLargeResults(t *testing.T) {
	root := t.TempDir()
	w := newEnvdTestWorkspace(t, root, false, 0)
	for _, tc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"grep", func(t *testing.T) {
			require.NoError(t, os.WriteFile(filepath.Join(root, "match.txt"), []byte(strings.Repeat(strings.Repeat("x", 480)+"\n", 200)), 0600))
			result, err := w.(workspace.Searcher).SearchMatches(t.Context(), workspace.SearchRequest{Pattern: "x", Limit: 200})
			require.NoError(t, err)
			require.Len(t, result.Matches, 200)
		}},
		{"directory", func(t *testing.T) {
			const size = 1300
			dir := filepath.Join(root, "dir")
			require.NoError(t, os.Mkdir(dir, 0700))
			for i := range size {
				require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("a-long-test-name-%04d.txt", i)), nil, 0600))
			}
			result, err := w.ReadDirectory(t.Context(), dir)
			require.NoError(t, err)
			require.Len(t, result, size)
		}},
	} {
		t.Run(tc.name, tc.run)
	}
}

// TestEnvdWorkspaceInstructions 验证只开放文件的非 Git 项目仍能读取目录规则。
func TestEnvdWorkspaceInstructions(t *testing.T) {
	root := t.TempDir()
	w := newEnvdTestWorkspace(t, root, true, 0)
	require.NoError(t, os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("Project instructions"), 0600))
	instructions, err := workspace.GetWorkspaceAgentsInstructions(t.Context(), w)
	require.NoError(t, err)
	require.Len(t, instructions, 1)
	require.Equal(t, "Project instructions", instructions[0].Text)
}

// TestEnvdWorkspaceCopyDirectory 验证上传目录的 tar 流落到机器上。
func TestEnvdWorkspaceCopyDirectory(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	local, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(source))
	require.NoError(t, err)
	remote := newEnvdTestWorkspace(t, target, false, 0)
	name := "readme.txt"
	data := []byte("directory archive")
	require.NoError(t, os.WriteFile(filepath.Join(source, name), data, 0600))
	destination := filepath.Join(target, "plugin")
	require.NoError(t, workspace.CopyDirectory(t.Context(), local, source, remote, destination, nil))
	got, err := os.ReadFile(filepath.Join(destination, name))
	require.NoError(t, err)
	require.Equal(t, data, got)
}

// TestEnvdSocketRelayReset 验证流重置会结束阻塞在套接字读、写上的转发。
func TestEnvdSocketRelayReset(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	remote := newEnvdTestWorkspace(t, t.TempDir(), false, 0)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	conn, err := remote.Dial(ctx, "tcp", listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	sock, err := listener.Accept()
	require.NoError(t, err)
	defer sock.Close()
	left, right := net.Pipe()
	defer right.Close()
	writing, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		relaySocket(conn.(envdlink.Stream), envdBlockingSocket{Conn: left, writing: writing})
	}()
	_, err = sock.Write([]byte("relay test"))
	require.NoError(t, err)
	select {
	case <-writing:
	case <-ctx.Done():
		t.Fatal("relay did not start writing")
	}
	require.NoError(t, conn.Close())
	select {
	case <-done:
	case <-time.After(150 * time.Millisecond):
		right.Close()
		<-done
		t.Fatal("reset did not unblock the socket")
	}
}

// TestEnvdDialCapabilities 验证 MCP 与交互接入分别使用各自的权限。
func TestEnvdDialCapabilities(t *testing.T) {
	for _, tc := range []struct {
		granted, requested defs.ExecutorCapability
		allowed            bool
	}{
		{defs.ExecutorCapabilityCommand, defs.ExecutorCapabilityCommand, true},
		{defs.ExecutorCapabilityBrowser, defs.ExecutorCapabilityCommand, false},
		{defs.ExecutorCapabilityDesktop, defs.ExecutorCapabilityDesktop, true},
		{defs.ExecutorCapabilityCommand, defs.ExecutorCapabilityBrowser, false},
	} {
		t.Run(string(tc.granted)+"_"+string(tc.requested), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			root := t.TempDir()
			remote, connections := newEnvdTestWorkspaceConnection(t, root, false, 0)
			connections.SetEnvdConnections([]envdlink.EnvdConnectionConfig{{ExecutorID: "machine", Token: "machine-token", OfflineKeep: time.Minute,
				OfflineWait: time.Second, WorkspaceDirectory: root, Capabilities: []defs.ExecutorCapability{tc.granted}}})
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer listener.Close()
			var conn net.Conn
			if tc.requested == defs.ExecutorCapabilityCommand {
				conn, err = remote.Dial(ctx, "tcp", listener.Addr().String())
			} else {
				conn, err = workspace.DialInteractive(ctx, remote, "tcp", listener.Addr().String(), tc.requested)
			}
			if tc.allowed {
				require.NoError(t, err)
				require.NoError(t, conn.Close())
			} else {
				require.ErrorIs(t, err, fs.ErrPermission)
			}
		})
	}
}

type envdBlockingSocket struct {
	net.Conn
	writing chan struct{}
}

func (s envdBlockingSocket) Write(data []byte) (int, error) {
	close(s.writing)
	return s.Conn.Write(data)
}

// TestEnvdWorkspaceUpdatedRoot 检查已经打开的文件工作区会采用新的配置根。
func TestEnvdWorkspaceUpdatedRoot(t *testing.T) {
	root := t.TempDir()
	remote, connections := newEnvdTestWorkspaceConnection(t, root, true, 0)
	require.NoError(t, remote.WriteFile(t.Context(), "note.txt", []byte("old workspace"), 0600, false))
	connections.SetEnvdConnections([]envdlink.EnvdConnectionConfig{{ExecutorID: "machine", Token: "machine-token", OfflineKeep: time.Minute, OfflineWait: time.Second, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityFile}, WorkspaceDirectory: t.TempDir()}})
	_, err := remote.ReadFile(t.Context(), "note.txt", 0, 32)
	require.ErrorIs(t, err, workspace.ErrOutsideWorkspace)
}
