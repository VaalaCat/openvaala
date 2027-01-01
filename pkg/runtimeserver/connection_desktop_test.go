package runtimeserver_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/go-desktop/backend/memory"
	"github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/frame"
	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/openvaala/internal/vnctest"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/runtimeserver"
	"github.com/VaalaCat/openvaala/pkg/telemetry/telemetrytest"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

// startDesktopTestServer 启动 local Executor 带指定桌面配置的 Server。
func startDesktopTestServer(t *testing.T, desktop *defs.DesktopConfig, configure ...func(*runtimeserver.RuntimeServerOpt)) *serverHarness {
	t.Helper()
	// 1. 启动 Server，再换上带桌面配置的 Executor 定义。
	h := startTestServer(t, configure...)
	definitions := newTestRuntimeOpt(h.store, h.model, h.defaultDirectory).Definitions
	executors, err := definitions.Executors.GetExecutors(t.Context(), "")
	require.NoError(t, err)
	executors[0].GetDefinition().Desktop = desktop
	_, err = h.runtime.SetDefinitions(t.Context(), definitions)
	require.NoError(t, err)
	return h
}

// TestDesktopRPC 检查流号隔离、队列满和响应及终态的顺序。
func TestDesktopRPC(t *testing.T) {
	for _, name := range []string{"full_stream_isolated", "detach_without_wait", "tail_before_closed", "resize_stalls_input", "oversize_vnc_clipboard", "max_clipboard"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			switch name {
			case "resize_stalls_input", "oversize_vnc_clipboard":
				testDesktopRPCVNC(t, ctx, name)
				return
			case "max_clipboard":
				testDesktopRPCMaxClipboard(t, ctx)
				return
			}
			// 1. 受控的来源只负责读写字节，连接和 RPC 走真实服务端。
			resume := make(chan struct{})
			var desktopConfig *defs.DesktopConfig
			var silent net.Listener
			if name == "full_stream_isolated" {
				var err error
				silent, err = net.Listen("tcp", "127.0.0.1:0")
				require.NoError(t, err)
				defer silent.Close()
				desktopConfig = &defs.DesktopConfig{VNCAddress: silent.Addr().String()}
			}
			h := startDesktopTestServer(t, desktopConfig, func(opt *runtimeserver.RuntimeServerOpt) {
				actual := opt.Runtime
				opt.Runtime = &desktopTestRuntime{Runtime: actual, run: func(streamCtx context.Context, p *runtime.AttachDesktopParams, stream io.ReadWriteCloser, preview runtime.DesktopPreview) error {
					defer stream.Close()
					switch p.ExecutorID {
					case "tail":
						_, err := stream.Write(bytes.Repeat([]byte{7}, 8*runtimeprotocol.MaxDesktopStreamPayload+6))
						if err != nil {
							return err
						}
						return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvdMissing, Message: "missing host", InstallCommand: "install host"}
					case "slow":
						if silent != nil {
							return actual.RunDesktop(streamCtx, &runtime.AttachDesktopParams{ProtocolVersion: p.ProtocolVersion}, stream, preview)
						}
						<-streamCtx.Done()
						select {
						case <-resume:
						case <-ctx.Done():
						}
						return context.Cause(streamCtx)
					default:
						data := make([]byte, 3)
						if _, err := io.ReadFull(stream, data); err != nil {
							return err
						}
						_, err := stream.Write(data)
						return err
					}
				}}
			})
			peer := h.dial(t)
			peer.initialize(t)
			attach := func(id string) (uint32, int) {
				t.Helper()
				var attached runtimeprotocol.DesktopAttachResult
				response := peer.callResult(t, "desktop/attach", runtime.AttachDesktopParams{ExecutorID: id, ProtocolVersion: session.Version}, &attached)
				require.NotZero(t, attached.StreamID)
				return attached.StreamID, response.sequence
			}
			write := func(payload []byte) { require.NoError(t, peer.conn.Write(ctx, websocket.MessageBinary, payload)) }
			next := func() clientMessage {
				t.Helper()
				select {
				case got := <-peer.notifications:
					return got
				case <-ctx.Done():
					t.Fatal(ctx.Err())
					return clientMessage{}
				}
			}
			assertClosed := func(msg clientMessage, id uint32, code desktopwire.DesktopErrorCode) desktopwire.DesktopError {
				t.Helper()
				var closed runtimeprotocol.DesktopClosedParams
				require.Equal(t, "desktop/closed", msg.Method)
				require.NoError(t, json.Unmarshal(msg.Params, &closed))
				require.Equal(t, id, closed.StreamID)
				require.Equal(t, code, closed.Error.Code)
				return closed.Error
			}
			// 2. 在相同连接上驱动流和普通请求，核对每个终态。
			switch name {
			case "tail_before_closed":
				id, responseSequence := attach("tail")
				for i := range 9 {
					msg := next()
					require.Greater(t, msg.sequence, responseSequence)
					frame, err := runtimeprotocol.DecodeMuxFrame(msg.binary)
					require.NoError(t, err)
					require.Equal(t, id, frame.StreamID)
					length := runtimeprotocol.MaxDesktopStreamPayload
					if i == 8 {
						length = 6
					}
					require.Equal(t, bytes.Repeat([]byte{7}, length), frame.Payload)
				}
				require.Equal(t, desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvdMissing, Message: "missing host", InstallCommand: "install host"}, assertClosed(next(), id, desktopwire.DesktopErrorEnvdMissing))
			case "full_stream_isolated", "detach_without_wait":
				slow, _ := attach("slow")
				echo, _ := attach("echo")
				if name == "full_stream_isolated" {
					require.NoError(t, silent.(*net.TCPListener).SetDeadline(time.Now().Add(3*time.Second)))
					conn, err := silent.Accept()
					require.NoError(t, err)
					defer conn.Close()
					for range 65 {
						write(runtimeprotocol.EncodeDesktopStream(slow, []byte{1}))
					}
				} else {
					peer.callResult(t, "desktop/detach", runtimeprotocol.DesktopDetachParams{StreamID: slow}, nil)
				}
				peer.callResult(t, "executor/list", runtimeprotocol.ListExecutorsParams{}, nil)
				close(resume)
				if name == "full_stream_isolated" {
					require.Contains(t, assertClosed(next(), slow, desktopwire.DesktopErrorConnectionLost).Message, "queue is full")
				}
				write(runtimeprotocol.EncodeDesktopStream(echo+42, []byte("bad")))
				wrongKind := runtimeprotocol.EncodeDesktopStream(echo, []byte("bad"))
				binary.BigEndian.PutUint16(wrongKind[2:], runtimeprotocol.StreamKindBrowserFrame)
				write(wrongKind)
				write(runtimeprotocol.EncodeDesktopStream(echo, make([]byte, runtimeprotocol.MaxDesktopStreamPayload+1)))
				write(runtimeprotocol.EncodeDesktopStream(echo, []byte("hey")))
				frame, err := runtimeprotocol.DecodeMuxFrame(next().binary)
				require.NoError(t, err)
				require.Equal(t, echo, frame.StreamID)
				require.Equal(t, "hey", string(frame.Payload))
				assertClosed(next(), echo, "")
			}
			select {
			case msg := <-peer.notifications:
				t.Fatalf("unexpected notification: %+v", msg)
			case <-time.After(25 * time.Millisecond):
			}
		})
	}
}

// TestDesktopRPCErrors 检查来源拒绝接入时的终态及会话令牌权限。
func TestDesktopRPCErrors(t *testing.T) {
	server := vnctest.NewServer(t, vnctest.ServerOpt{Width: 64, Height: 48, Password: "right"})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	refused := listener.Addr().String()
	require.NoError(t, listener.Close())
	for _, tt := range []struct {
		name, executorID, address, password, message string
		code                                         desktopwire.DesktopErrorCode
	}{
		{name: "unknown executor", executorID: "missing", code: desktopwire.DesktopErrorNotSupported, message: "desktop executor not found"},
		{name: "unreachable", address: refused, code: desktopwire.DesktopErrorConnectFailed, message: "connection refused"},
		{name: "wrong password", address: server.Address(), password: "wrong", code: desktopwire.DesktopErrorPasswordRejected, message: "VNC password rejected"},
		{name: "session token denied"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 鉴权失败在 RPC 响应中返回，桌面来源失败用流的结束通知返回。
			h := startDesktopTestServer(t, &defs.DesktopConfig{VNCAddress: tt.address, VNCPassword: tt.password})
			peer := h.dial(t)
			peer.initialize(t)
			if tt.name == "session token denied" {
				var conversation runtimeprotocol.ConversationResult
				peer.callResult(t, "conversation/create", runtimeprotocol.CreateConversationParams{AgentName: "assistant"}, &conversation)
				scoped := newSessionRPCClient(t, h, conversation.Conversation)
				for _, method := range []string{"desktop/attach", "desktop/detach", "desktop/join"} {
					got := scoped.call(t, method, struct{}{}).Error
					require.NotNil(t, got)
					require.Contains(t, got.Message, "permission denied")
				}
				return
			}
			var attached runtimeprotocol.DesktopAttachResult
			response := peer.callResult(t, "desktop/attach", runtime.AttachDesktopParams{ExecutorID: tt.executorID, ProtocolVersion: session.Version}, &attached)
			select {
			case msg := <-peer.notifications:
				require.Greater(t, msg.sequence, response.sequence)
				require.Equal(t, "desktop/closed", msg.Method)
				var closed runtimeprotocol.DesktopClosedParams
				require.NoError(t, json.Unmarshal(msg.Params, &closed))
				require.Equal(t, attached.StreamID, closed.StreamID)
				require.Equal(t, tt.code, closed.Error.Code)
				require.Contains(t, closed.Error.Message, tt.message)
			case <-time.After(5 * time.Second):
				t.Fatal("missing desktop/closed")
			}
		})
	}
}

// TestDesktopRPCProcessExit 检查真实子进程的 127 和结构化退出经桌面流返回。
func TestDesktopRPCProcessExit(t *testing.T) {
	for _, tt := range []struct {
		name, script string
		want         desktopwire.DesktopError
	}{
		{"exit_127", "exit 127", desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvdMissing, Message: "openvaala-envd not found", InstallCommand: defs.GetEnvdInstallCommand(defs.GetBuildVersion())}},
		{"structured_after_tail", `printf '\001\000\000\000\003GDS'; printf '%s\n' 'openvaala-envd-error: {"code":"environment_missing","message":"no display","install_command":"install display"}' >&2; exit 1`, desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvironmentMissing, Message: "no display"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. SSH 分支在本机隔离目录执行桌面宿主的退出脚本。
			h := startTestServer(t)
			if _, err := exec.LookPath("/bin/bash"); err != nil {
				t.Skip("需要 Bash")
			}
			home := os.Getenv("HOME")
			bin := filepath.Join(home, ".local", "bin")
			require.NoError(t, os.MkdirAll(bin, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(bin, "openvaala-envd"), []byte("#!/bin/sh\n"+tt.script+"\n"), 0700))
			definitions := newTestRuntimeOpt(h.store, h.model, h.defaultDirectory).Definitions
			definitions.Executors = executor.NewConfigExecutorProvider([]executor.Executor{&attachmentSSHExecutor{
				definition: defs.ExecutorDefinition{ID: "host", Kind: defs.ExecutorKindSSH, WorkspaceDirectory: h.defaultDirectory, Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityDesktop}}, home: home,
			}})
			_, err := h.runtime.SetDefinitions(t.Context(), definitions)
			require.NoError(t, err)
			peer := h.dial(t)
			peer.initialize(t)
			var attached runtimeprotocol.DesktopAttachResult
			peer.callResult(t, "desktop/attach", runtime.AttachDesktopParams{ExecutorID: "host", ProtocolVersion: session.Version}, &attached)
			// 2. 终态排在宿主最后的 stdout 字节之后。
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var received []byte
			for {
				select {
				case msg := <-peer.notifications:
					if len(msg.binary) != 0 {
						frame, err := runtimeprotocol.DecodeMuxFrame(msg.binary)
						require.NoError(t, err)
						require.Equal(t, attached.StreamID, frame.StreamID)
						received = append(received, frame.Payload...)
						continue
					}
					var closed runtimeprotocol.DesktopClosedParams
					require.Equal(t, "desktop/closed", msg.Method)
					require.NoError(t, json.Unmarshal(msg.Params, &closed))
					require.Equal(t, attached.StreamID, closed.StreamID)
					require.Equal(t, tt.want, closed.Error)
					if tt.name == "structured_after_tail" {
						require.Equal(t, "GDS", string(received))
					} else {
						require.Empty(t, received)
					}
					return
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		})
	}
}

func TestDesktopJoin(t *testing.T) {
	for _, tt := range []struct {
		name     string
		invalid  bool
		withhold bool
	}{
		{name: "加入桌面"},
		{name: "错误的桌面 ID", invalid: true},
		{name: "小图无人确认时只关闭专用连接", withhold: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source := make(chan runtime.DesktopPreview, 1)
			h := startDesktopTestServer(t, nil, func(opt *runtimeserver.RuntimeServerOpt) {
				opt.Runtime = &desktopTestRuntime{Runtime: opt.Runtime, run: func(ctx context.Context, _ *runtime.AttachDesktopParams, stream io.ReadWriteCloser, preview runtime.DesktopPreview) error {
					source <- preview
					_, err := io.Copy(stream, stream)
					return err
				}}
			})
			main := dialInitialized(t, h)
			var attach runtimeprotocol.DesktopAttachResult
			main.callResult(t, "desktop/attach", runtime.AttachDesktopParams{ProtocolVersion: session.Version}, &attach)
			id := runtimeprotocol.JoinDesktopParams{DesktopID: attach.DesktopID}
			lane := dialInitialized(t, h)
			if tt.invalid {
				id.DesktopID += "invalid"
			} else {
				require.NotEmpty(t, id.DesktopID)
			}
			response := lane.call(t, "desktop/join", id)
			if tt.invalid {
				require.NotNil(t, response.Error)
				return
			}
			require.Nil(t, response.Error)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			var preview runtime.DesktopPreview
			select {
			case preview = <-source:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			require.NoError(t, preview.WaitSend(ctx))
			require.Equal(t, 8<<10, preview.MaxDatagramSize())
			require.False(t, preview.TrySend(make([]byte, (8<<10)+1)))
			for n := byte(0); n < 2; n++ {
				require.True(t, preview.TrySend([]byte{n}))
				select {
				case got := <-lane.notifications:
					require.Equal(t, runtimeprotocol.EncodeDesktopPreview([]byte{n}), got.binary)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			require.False(t, preview.TrySend([]byte{3}))
			if !tt.withhold {
				require.NoError(t, lane.conn.Write(ctx, websocket.MessageBinary, runtimeprotocol.EncodeDesktopPreview(nil)))
				require.NoError(t, preview.WaitSend(ctx))
				require.True(t, preview.TrySend([]byte{4}))
				select {
				case <-lane.notifications:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				require.NoError(t, lane.conn.CloseNow())
			}
			select {
			case _, open := <-lane.notifications:
				require.False(t, open)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			require.Eventually(t, func() bool { return preview.MaxDatagramSize() == 0 }, time.Second, 5*time.Millisecond)
			require.NoError(t, main.conn.Write(ctx, websocket.MessageBinary, runtimeprotocol.EncodeDesktopStream(attach.StreamID, []byte("ok"))))
			select {
			case got := <-main.notifications:
				require.Equal(t, runtimeprotocol.EncodeDesktopStream(attach.StreamID, []byte("ok")), got.binary)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			replacement := dialInitialized(t, h)
			replacement.callResult(t, "desktop/join", id, nil)
			require.NoError(t, preview.WaitSend(ctx))
			main.callResult(t, "desktop/detach", runtimeprotocol.DesktopDetachParams{StreamID: attach.StreamID}, nil)
			select {
			case _, open := <-replacement.notifications:
				require.False(t, open)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

// desktopTestRuntime 为测试绑定可控的桌面字节源，保留 Runtime 的其余行为。
type desktopTestRuntime struct {
	runtime.Runtime
	run func(context.Context, *runtime.AttachDesktopParams, io.ReadWriteCloser, runtime.DesktopPreview) error
}

func (r *desktopTestRuntime) RunDesktop(ctx context.Context, p *runtime.AttachDesktopParams, stream io.ReadWriteCloser, preview runtime.DesktopPreview) error {
	return r.run(ctx, p, stream, preview)
}

// testDesktopRPCVNC 用 GDS1 客户端检查 VNC 操作等待或失败时仍可继续看画面。
func testDesktopRPCVNC(t *testing.T, ctx context.Context, scenario string) {
	t.Helper()
	// 1. 通过测试客户端接入很小的可调尺寸屏幕。
	upstream := vnctest.NewServer(t, vnctest.ServerOpt{Width: 32, Height: 24, EnableResize: true})
	peer := startDesktopTestServer(t, &defs.DesktopConfig{VNCAddress: upstream.Address()}).dial(t)
	peer.initialize(t)
	var attached runtimeprotocol.DesktopAttachResult
	response := peer.callResult(t, "desktop/attach", runtime.AttachDesktopParams{ProtocolVersion: session.Version}, &attached)
	stream := &testDesktopRPCStream{ctx: ctx, peer: peer, id: attached.StreamID, responseSequence: response.sequence}
	client, err := session.Connect(ctx, stream, session.ClientConfig{TrustedStream: true, Requested: session.FeatureFrames | session.FeatureInput | session.FeatureResize | session.FeatureClipboard})
	require.NoError(t, err)
	defer client.Close()
	first, err := client.NextFrame(ctx)
	require.NoError(t, err)
	require.Equal(t, image.Rect(0, 0, 32, 24), first.Buffer.Bounds())
	next := func() vnctest.Event {
		for {
			select {
			case event := <-upstream.Events():
				if event.Kind != vnctest.EventUpdateRequest {
					return event
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
				return vnctest.Event{}
			}
		}
	}
	if scenario == "oversize_vnc_clipboard" {
		// 2. 超过 VNC 上限只拒绝剪贴板请求，不结束桌面。
		err := client.SetClipboard(ctx, desktop.ClipboardContent{Text: strings.Repeat("a", (1<<20)+1)})
		require.ErrorContains(t, err, desktop.ErrInvalidClipboard.Error())
		for _, down := range []bool{true, false} {
			require.NoError(t, client.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: 'a', Down: down}))
			require.Equal(t, vnctest.Event{Kind: vnctest.EventKey, Keysym: 'a', IsDown: down}, next())
		}
		require.NoError(t, client.Input(ctx, desktop.Event{Kind: desktop.Pointer, Position: image.Pt(3, 4)}))
		require.Equal(t, vnctest.Event{Kind: vnctest.EventPointer, X: 3, Y: 4}, next())
		upstream.Fill(image.Rect(0, 0, 4, 4), color.RGBA{R: 255, A: 255})
		second, err := client.NextFrame(ctx)
		require.NoError(t, err)
		require.Greater(t, second.Sequence, first.Sequence)
		return
	}
	// 2. 让 resize 挂起，单独提交流和键盘请求。放行不依赖提交全部完成。
	resized := make(chan error, 1)
	go func() { resized <- client.ResizeDesktop(ctx, image.Pt(32, 24)) }()
	require.Equal(t, vnctest.Event{Kind: vnctest.EventResize, Width: 32, Height: 24}, next())
	submitted := make(chan error, 1)
	go func() {
		for i := range 32 {
			if err := client.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: 'a', Down: i%2 == 0}); err != nil {
				submitted <- err
				return
			}
		}
		submitted <- nil
	}()
	upstream.Fill(image.Rect(0, 0, 4, 4), color.RGBA{R: 255, A: 255})
	second, err := client.NextFrame(ctx)
	require.NoError(t, err)
	require.Greater(t, second.Sequence, first.Sequence)
	layout := []byte{1, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 32, 0, 24, 0, 0, 0, 0}
	upstream.SendRects(vnctest.Rect{X: 1, Width: 32, Height: 24, Encoding: vnctest.EncodingExtendedDesktopSize, Data: layout})
	require.NoError(t, <-resized)
	for i := range 32 {
		require.Equal(t, vnctest.Event{Kind: vnctest.EventKey, Keysym: 'a', IsDown: i%2 == 0}, next())
	}
	require.NoError(t, <-submitted)
	upstream.Fill(image.Rect(0, 0, 4, 4), color.RGBA{B: 255, A: 255})
	third, err := client.NextFrame(ctx)
	require.NoError(t, err)
	require.Greater(t, third.Sequence, second.Sequence)
}

// testDesktopRPCMaxClipboard 暂停 Session 读入，检查整条 8 MiB 剪贴板能排入流队列。
func testDesktopRPCMaxClipboard(t *testing.T, ctx context.Context) {
	t.Helper()
	// 1. 真实 GDS1 服务端操作内存剪贴板，并可暂停读取入站字节。
	pixels, err := frame.New(32, 24, 0)
	require.NoError(t, err)
	capture, err := memory.NewOwned(pixels)
	require.NoError(t, err)
	clips := &desktopTestClipboard{Desktop: capture, text: make(chan string, 1)}
	resume := make(chan struct{})
	var paused atomic.Bool
	h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) {
		opt.Runtime = &desktopTestRuntime{Runtime: opt.Runtime, run: func(ctx context.Context, _ *runtime.AttachDesktopParams, stream io.ReadWriteCloser, _ runtime.DesktopPreview) error {
			return session.NewServer(clips, session.ServerConfig{TrustedStream: true, AllowClipboard: true}).ServeConn(ctx,
				&desktopPausedReader{ReadWriteCloser: stream, ctx: ctx, paused: &paused, resume: resume})
		}}
	})
	peer := h.dial(t)
	peer.initialize(t)
	var attached runtimeprotocol.DesktopAttachResult
	response := peer.callResult(t, "desktop/attach", runtime.AttachDesktopParams{ProtocolVersion: session.Version}, &attached)
	stream := &testDesktopRPCStream{ctx: ctx, peer: peer, id: attached.StreamID, responseSequence: response.sequence}
	client, err := session.Connect(ctx, stream, session.ClientConfig{TrustedStream: true, Requested: session.FeatureFrames | session.FeatureClipboard})
	require.NoError(t, err)
	require.True(t, client.Features().Has(session.FeatureClipboard))
	defer client.Close()
	first, err := client.NextFrame(ctx)
	require.NoError(t, err)
	// 2. 等客户端写出完整消息，再放行服务端读取。
	paused.Store(true)
	stream.segmentCount.Store(0)
	sent := make(chan struct{})
	stream.clipboardSent = sent
	want := strings.Repeat("text-0123456789---", (desktop.MaxClipboardBytes+17)/18)[:desktop.MaxClipboardBytes]
	result := make(chan error, 1)
	go func() { result <- client.SetClipboard(ctx, desktop.ClipboardContent{Text: want}) }()
	select {
	case <-sent:
	case err := <-result:
		t.Fatalf("clipboard returned before all segments were sent: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.EqualValues(t, 34, stream.segmentCount.Load())
	close(resume)
	require.NoError(t, <-result)
	select {
	case got := <-clips.text:
		require.True(t, want == got, "clipboard bytes differ")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// 3. RPC 和画面仍能在这条连接上继续。
	peer.callResult(t, "executor/list", runtimeprotocol.ListExecutorsParams{}, nil)
	require.NoError(t, capture.Publish(pixels))
	second, err := client.NextFrame(ctx)
	require.NoError(t, err)
	require.Greater(t, second.Sequence, first.Sequence)
}

// desktopTestClipboard 提供 Session 的内存剪贴板。
type desktopTestClipboard struct {
	*memory.Desktop
	text chan string
}

func (*desktopTestClipboard) ClipboardSnapshot(context.Context) (desktop.ClipboardSnapshot, <-chan struct{}, error) {
	return desktop.ClipboardSnapshot{}, nil, nil
}

func (d *desktopTestClipboard) SetClipboard(ctx context.Context, clip desktop.ClipboardContent) error {
	select {
	case d.text <- clip.Text:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// desktopPausedReader 在剪贴板发送期间暂停服务端读取。
type desktopPausedReader struct {
	io.ReadWriteCloser
	ctx    context.Context
	paused *atomic.Bool
	resume <-chan struct{}
}

func (s *desktopPausedReader) Read(p []byte) (int, error) {
	if s.paused.Load() {
		select {
		case <-s.resume:
		case <-s.ctx.Done():
			return 0, s.ctx.Err()
		}
	}
	return s.ReadWriteCloser.Read(p)
}

// testDesktopRPCStream 将测试连接的桌面段拼成 GDS1 读写流。
type testDesktopRPCStream struct {
	ctx              context.Context
	peer             *testClient
	id               uint32
	responseSequence int
	unread           []byte
	segmentCount     atomic.Int32
	clipboardSent    chan struct{}
}

func (s *testDesktopRPCStream) Read(p []byte) (int, error) {
	// 1. 检查每段都晚于 attach 响应，保留短读余量。
	for len(s.unread) == 0 {
		select {
		case msg, ok := <-s.peer.notifications:
			if !ok {
				return 0, io.EOF
			}
			if msg.sequence <= s.responseSequence {
				return 0, fmt.Errorf("desktop data arrived before attach")
			}
			if len(msg.binary) == 0 {
				return 0, fmt.Errorf("unexpected %s: %s", msg.Method, msg.Params)
			}
			frame, err := runtimeprotocol.DecodeMuxFrame(msg.binary)
			if err != nil || frame.StreamID != s.id || frame.Kind != runtimeprotocol.StreamKindDesktop {
				return 0, fmt.Errorf("invalid desktop frame: %v", err)
			}
			s.unread = frame.Payload
		case <-s.ctx.Done():
			return 0, s.ctx.Err()
		}
	}
	n := copy(p, s.unread)
	s.unread = s.unread[n:]
	return n, nil
}

func (s *testDesktopRPCStream) Write(p []byte) (int, error) {
	// 1. 逐段发送，长写入也遵守桌面段上限。
	written := 0
	isClipboard := len(p) > desktop.MaxClipboardBytes
	for len(p) != 0 {
		n := min(len(p), runtimeprotocol.MaxDesktopStreamPayload)
		if err := s.peer.conn.Write(s.ctx, websocket.MessageBinary, runtimeprotocol.EncodeDesktopStream(s.id, p[:n])); err != nil {
			return written, err
		}
		s.segmentCount.Add(1)
		written += n
		p = p[n:]
	}
	if isClipboard && s.clipboardSent != nil {
		close(s.clipboardSent)
	}
	return written, nil
}

func (s *testDesktopRPCStream) Close() error { return s.peer.conn.CloseNow() }

// TestDesktopAttachWaitsForResponse 暂停回复的写出，核对接入不会先运行。
func TestDesktopAttachWaitsForResponse(t *testing.T) {
	for _, disconnectEarly := range []bool{false, true} {
		t.Run(fmt.Sprint("disconnect=", disconnectEarly), func(t *testing.T) {
			started := make(chan struct{}, 1)
			h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) {
				opt.Runtime = &desktopTestRuntime{Runtime: opt.Runtime, run: func(_ context.Context, _ *runtime.AttachDesktopParams, stream io.ReadWriteCloser, _ runtime.DesktopPreview) error {
					defer stream.Close()
					started <- struct{}{}
					_, err := stream.Write([]byte("data"))
					return err
				}}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			conn := testMessageConn{in: make(chan []byte), out: make(chan []byte)}
			done := make(chan error, 1)
			go func() { done <- h.server.ServeMessageConn(ctx, conn, testToken) }()
			defer func() { cancel(); <-done }()
			send := func(text string) {
				t.Helper()
				select {
				case conn.in <- []byte(text):
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			read := func() []byte {
				t.Helper()
				select {
				case b := <-conn.out:
					return b
				case <-ctx.Done():
					t.Fatal(ctx.Err())
					return nil
				}
			}
			require.JSONEq(t, `{"ok":true}`, string(read()))
			send(fmt.Sprintf(`{"id":1,"method":"initialize","params":{"protocol_version":%q}}`, runtimeprotocol.ProtocolVersion))
			require.Contains(t, string(read()), `"id":1`)
			send(fmt.Sprintf(`{"id":2,"method":"desktop/attach","params":{"protocol_version":%d}}`, session.Version))
			send(`{"id":3,"method":"executor/list"}`)
			select {
			case <-started:
				t.Fatal("桌面在接入回复写出前启动")
			case <-time.After(30 * time.Millisecond):
			}
			if disconnectEarly {
				return
			}
			require.Contains(t, string(read()), `"stream_id":1`)
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			var gotData, gotClosed, gotList bool
			for !gotClosed || !gotList {
				payload := read()
				switch {
				case payload[0] == runtimeprotocol.MuxVersion:
					gotData = true
				case bytes.Contains(payload, []byte(`"desktop/closed"`)):
					require.True(t, gotData)
					gotClosed = true
				case bytes.Contains(payload, []byte(`"id":3`)):
					gotList = true
				default:
					t.Fatalf("unexpected frame %s", payload)
				}
			}
		})
	}
}

func TestDesktopHostSessionWarning(t *testing.T) {
	logs := telemetrytest.NewPipeline(t)
	message := "session: invalid wire message: host.visual_ack expected=1 received=2 sent=0"
	h := startTestServerWithIdleTimeout(t, logs.Telemetry, 0, func(opt *runtimeserver.RuntimeServerOpt) {
		opt.Runtime = &desktopTestRuntime{Runtime: opt.Runtime, run: func(context.Context, *runtime.AttachDesktopParams, io.ReadWriteCloser, runtime.DesktopPreview) error {
			return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectionLost, Message: message}
		}}
	})
	peer := h.dial(t)
	peer.initialize(t)
	var attached runtimeprotocol.DesktopAttachResult
	peer.callResult(t, "desktop/attach", runtime.AttachDesktopParams{ExecutorID: "test-executor", ProtocolVersion: session.Version}, &attached)
	logs.WaitLogRecords(t, "desktop host session ended", 1)
	warnings := logs.GetLogRecords(t, "desktop host session ended")
	require.Len(t, warnings, 1)
	require.NotEmpty(t, attached.DesktopID)
	require.Equal(t, attached.DesktopID, warnings[0]["desktop_id"])
	require.Equal(t, "test-executor", warnings[0]["executor"])
	require.Equal(t, message, warnings[0]["error"])
	require.Equal(t, "WARN", warnings[0]["level"])
	t.Log(warnings[0])
}
