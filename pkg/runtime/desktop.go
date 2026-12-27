package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktophost"
	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/go-desktop/protocol/rfb"
	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// desktopConnectTimeout 是 VNC 拨号加握手的总时限。
const desktopConnectTimeout = 10 * time.Second

// DesktopPreview 是桌面来源可用的专用小图连接；经 envd 时逐段移交发送额度。
type DesktopPreview interface {
	session.PreviewLane
	desktopwire.DesktopPreview
}

// RunDesktop 选择画面来源，并将一次桌面接入接到 GDS1 流。
func (r *runtimeImpl) RunDesktop(ctx context.Context, params *AttachDesktopParams, stream io.ReadWriteCloser, preview DesktopPreview) error {
	defer stream.Close()

	// 1. 按 ID 取 Executor，检查配置是否允许接入。
	executorID := cmp.Or(params.ExecutorID, defs.LocalExecutorID)
	executors, err := r.definitions.Load().conversationDefinitions.Executors.GetExecutors(ctx, "")
	if err != nil {
		return err
	}
	index := slices.IndexFunc(executors, func(listed executor.Executor) bool { return listed.GetDefinition().ID == executorID })
	if index < 0 {
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorNotSupported, Message: "desktop executor not found"}
	}
	selected := executors[index]
	definition := selected.GetDefinition()
	useVNC := definition.Desktop != nil && definition.Desktop.VNCAddress != ""
	if definition.Kind == defs.ExecutorKindEnvd {
		connection, ok := r.envdConnections.GetConnection(executorID)
		if !ok {
			return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorNotSupported, Message: "desktop executor not found"}
		}
		if !useVNC {
			return connection.RunDesktop(ctx, params.ProtocolVersion, stream, preview)
		}
		capabilities, _ := connection.GetCapabilities()
		if !slices.Contains(capabilities, defs.ExecutorCapabilityDesktop) {
			return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorNotSupported, Message: "executor does not support desktop access"}
		}
	} else if !definition.IsCapable(defs.ExecutorCapabilityDesktop) {
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorNotSupported, Message: "executor does not support desktop access"}
	}
	if useVNC && params.ProtocolVersion != session.Version {
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorVersionMismatch, Message: fmt.Sprintf("desktop protocol version %d does not match %d", params.ProtocolVersion, session.Version)}
	}

	// 2. 为这次接入打开独占工作区。本机和 SSH 共用进程路径。
	ws, err := selected.NewWorkspace(ctx, &executor.NewWorkspaceRequest{RootDirectory: definition.WorkspaceDirectory})
	if err != nil {
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: "could not open desktop workspace: " + err.Error()}
	}
	if !useVNC {
		command, err := getDesktopProcessRequest(definition.Kind, params.ProtocolVersion)
		if err != nil {
			_ = ws.Close()
			return err
		}
		return desktophost.RunProcess(ctx, ws, command, stream, preview)
	}

	// 3. 在同一个时限内拨号和握手，会话结束后再关闭 RFB。
	closeWorkspace := sync.OnceValue(ws.Close)
	defer closeWorkspace()
	ctx, stopOnline := workspace.WithEnvdOnline(ctx, ws)
	defer stopOnline()
	connectCtx, cancelConnect := context.WithTimeout(ctx, desktopConnectTimeout)
	defer cancelConnect()
	conn, err := workspace.DialInteractive(connectCtx, ws, "tcp", definition.Desktop.VNCAddress, defs.ExecutorCapabilityDesktop)
	if err != nil {
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: "could not dial VNC: " + cmp.Or(context.Cause(connectCtx), err).Error()}
	}
	vncStream := &desktopVNCStream{ReadWriteCloser: conn, closeWorkspace: closeWorkspace}
	handshakeClosed := make(chan struct{})
	stopHandshake := context.AfterFunc(connectCtx, func() {
		defer close(handshakeClosed)
		_ = vncStream.Close()
	})
	rfbCtx, stopRFB := context.WithCancel(context.WithoutCancel(ctx))
	defer stopRFB()
	password := definition.Desktop.VNCPassword
	client, err := rfb.Connect(rfbCtx, vncStream, rfb.ClientConfig{
		AllowNone: password == "", VNCPassword: password, TruncateVNCPassword: true,
		EnableClipboard: true, LegacyClipboardUTF8Fallback: true, EnableCursor: true,
		EnableExtendedDesktopSize: true, EnableTypeText: true,
	})
	if !stopHandshake() {
		<-handshakeClosed
		err = connectCtx.Err()
	}
	cancelConnect()
	if errors.Is(err, rfb.ErrAuthentication) {
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorPasswordRejected, Message: "VNC password rejected"}
	}
	if err != nil {
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: "could not connect to VNC: " + err.Error()}
	}

	// 4. 等首帧后协商 GDS1；会话结束后等 RFB 读循环退出。
	runCtx, cancel := context.WithCancelCause(ctx)
	source := rfb.NewSource(client)
	sourceDone := make(chan struct{})
	go func() {
		defer close(sourceDone)
		cancel(source.Run(rfbCtx))
	}()
	defer func() {
		stopRFB()
		cancel(context.Canceled)
		<-sourceDone
	}()
	if _, _, err := source.Snapshot(runCtx); err != nil {
		cause := cmp.Or(context.Cause(runCtx), err)
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: "could not read first VNC frame: " + cause.Error()}
	}
	server := session.NewServer(source, session.ServerConfig{
		TrustedStream: true, AllowInput: true, AllowClipboard: true, AllowJPEG: true,
		AllowResize: source.IsResizeSupported(), Hybrid: &session.AdaptiveVideoPolicy{},
		Pacing: &session.PacingPolicy{},
	})
	// 5. 先让 Session 释放输入；取消后最多给它两秒完成收尾。
	stopRelease := context.AfterFunc(runCtx, func() {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-sourceDone:
		case <-timer.C:
			stopRFB()
		}
	})
	defer stopRelease()
	if err := server.ServeLanes(runCtx, session.Lanes{Control: stream, Preview: preview}); err != nil {
		cause := cmp.Or(context.Cause(runCtx), err)
		return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectionLost, Message: "desktop connection lost: " + cause.Error()}
	}
	return nil
}

// desktopVNCStream 将独占工作区的连接交给 RFB 客户端。
type desktopVNCStream struct {
	io.ReadWriteCloser
	closeWorkspace func() error
}

// Close 关闭 VNC 连接和独占工作区。
func (s *desktopVNCStream) Close() error {
	// 1. 先关工作区的 SSH 传输，再关可能阻塞的 VNC 通道。
	return errors.Join(s.closeWorkspace(), s.ReadWriteCloser.Close())
}

// getDesktopProcessRequest 生成指定 Executor 上启动 stdio 桌面的命令。
func getDesktopProcessRequest(kind defs.ExecutorKind, version uint32) (workspace.ProcessRequest, error) {
	// 1. 两类进程接收相同的参数，SSH 只在远端查找 openvaala-envd。
	args := fmt.Sprintf(" envd desktop stdio --session-version %d", version)
	switch kind {
	case defs.ExecutorKindLocal:
		return desktophost.LocalProcessRequest(version)
	case defs.ExecutorKindSSH:
		// 2. SSH 工作区在远端用 Bash 执行这条命令。
		return workspace.ProcessRequest{Command: `export PATH="$HOME/.local/bin:$HOME/go/bin:/usr/local/bin:$PATH"; host=$(command -v openvaala-envd); test -x "$host" || exit 127; ` +
			`version=$("$host" --version 2>/dev/null); ` +
			`printf '%s%s\t%s\n' '` + desktopwire.ProcessVersionPrefix + `' "${version#openvaala-envd version }" "$(realpath "$host" 2>/dev/null)" >&2; exec "$host"` + args}, nil
	default:
		return workspace.ProcessRequest{}, &desktopwire.DesktopError{Code: desktopwire.DesktopErrorNotSupported, Message: "executor does not support desktop access"}
	}
}
