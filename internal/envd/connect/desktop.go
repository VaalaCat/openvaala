package connect

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktophost"
	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"go.opentelemetry.io/otel/attribute"
)

// runDesktop 启动自身的桌面采集进程，分开发送清晰画面和小图。
func (s *envdSession) runDesktop(ctx context.Context, req *envdlink.Request) (*envdlink.Reply, error) {
	// 1. 取得一次性桌面的主流和采集参数。
	if len(req.Streams) != 1 {
		return nil, errors.New("envd desktop requires one stream")
	}
	stream := req.Streams[0]
	defer stream.CloseWrite()
	var params envdlink.DesktopRequest
	if err := json.Unmarshal(req.Params, &params); err != nil || params.DesktopID == "" {
		return nil, errors.New("invalid envd desktop request")
	}
	ctx = telemetry.ContextWithAttrs(ctx, attribute.String("envd_desktop_id", params.DesktopID))
	telemetry.GetLogger(ctx).Debug("desktop start request received")
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(stream.GetResetContext(), cancel)
	defer stop()
	defer cancel()
	command, err := desktophost.LocalProcessRequest(params.ProtocolVersion)
	if err != nil {
		return desktopReply(err), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return desktopReply(err), nil
	}
	local, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(home))
	if err != nil {
		return desktopReply(err), nil
	}

	// 2. 用主流收输入和 App 的额度，单独拨号发送小图。
	preview := desktopwire.NewForwardingPreviewSender(ctx)
	var tasks sync.WaitGroup
	defer func() { cancel(); tasks.Wait() }()
	for lane := range uint8(desktopwire.PreviewConnections) {
		tasks.Go(func() { s.runDesktopPreview(ctx, params.DesktopID, lane, preview) })
	}
	endpoint := &desktopCaptureStream{Stream: stream, ctx: ctx, cancel: cancel}
	endpoint.input = desktopwire.ControlReader{In: desktopCaptureInput{endpoint}, Preview: preview}
	return desktopReply(desktophost.RunProcess(ctx, local, command, endpoint, preview)), nil
}

type desktopCaptureStream struct {
	envdlink.Stream
	ctx    context.Context
	cancel context.CancelFunc
	input  desktopwire.ControlReader
}

type desktopCaptureInput struct{ stream *desktopCaptureStream }

func (r desktopCaptureInput) Read(p []byte) (int, error) {
	return r.stream.ReadContext(r.stream.ctx, p)
}
func (s *desktopCaptureStream) Read(p []byte) (int, error) { return s.input.Read(p) }
func (s *desktopCaptureStream) Close() error               { s.cancel(); return nil }

func desktopReply(err error) *envdlink.Reply {
	var desktopErr *desktopwire.DesktopError
	if !errors.As(err, &desktopErr) {
		desktopErr = &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: err.Error()}
	}
	body, _ := json.Marshal(desktopErr)
	return &envdlink.Reply{Body: body}
}

// runDesktopPreview 反复拨通一个小图槽；每次续接结算上一条连接丢掉的小图。
func (s *envdSession) runDesktopPreview(ctx context.Context, desktopID string, lane uint8, preview *desktopwire.PreviewSender) {
	hello := envdlink.Hello{ProtocolVersion: envdlink.ProtocolVersion, DesktopID: desktopID, PreviewLane: lane}
	backoff := time.Second
	var queued uint64
	for ctx.Err() == nil {
		conn, reply, err := dialEnvd(ctx, s.dialer, s.dialURL, s.token, s.target, hello)
		if err == nil {
			if reply.Error == nil && preview.ReconcileRemoteCredits(queued, reply.Received) {
				queued = reply.Received + preview.RunLane(ctx, conn)
				backoff = time.Second
			}
			_ = conn.Close()
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
		backoff = min(2*backoff, 10*time.Second)
	}
}
