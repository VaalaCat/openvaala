package runtimeserver

import (
	"context"
	"strings"

	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// minDesktopHostVersion 是桌面面板支持的最低 openvaala-envd 发布版本。
const minDesktopHostVersion = "v0.11.6"

// desktopStream 是交给 Runtime 读写的一条桌面流。连接取消会传给流，Close 只取消本流。
type desktopStream struct {
	streamID  uint32
	desktopID string
	preview   *desktopwire.PreviewSender
	ctx       context.Context
	cancel    context.CancelCauseFunc
	// inbound 由接入任务持有；由连接读循环投递，不关闭通道。
	inbound chan []byte
	// unread 是上一段未读完的字节，只由 Read 使用。
	unread []byte
	// outgoing 是连接的 P2 发送队列，由连接的 writer 消费。
	outgoing chan<- outgoingFrame
}

// ReportDesktopHostVersion 在采集端版本过旧时尽力发送升级提示。
func (s *desktopStream) ReportDesktopHostVersion(envdVersion, envdPath string) {
	// 1. 比较采集端和最低版本，保留 serve 版本供升级命令使用。
	serveVersion := defs.GetBuildVersion()
	if !isDesktopHostOutdated(serveVersion, envdVersion) || s.ctx.Err() != nil {
		return
	}
	// 2. 有发送空位才交付通知，不等待连接。
	params := runtimeprotocol.DesktopHostVersionMismatchParams{
		StreamID: s.streamID, EnvdVersion: envdVersion, ServeVersion: serveVersion,
		UpgradeCommand: defs.GetEnvdUpgradeCommand(serveVersion, envdPath),
	}
	select {
	case s.outgoing <- outgoingFrame{message: &runtimeprotocol.JSONRPCMessage{Method: "desktop/host_version_mismatch", Params: params}}:
	default:
	}
}

// isDesktopHostOutdated 采集端是否低于最低版本，或仍应按旧规则提示版本缺失？
func isDesktopHostOutdated(serveVersion, envdVersion string) bool {
	// 1. 显式上报空版本沿用原处理；开发构建不参与比较。
	if envdVersion == "" {
		return strings.TrimSuffix(serveVersion, "+dirty") != "dev"
	}
	envdVersion = "v" + strings.TrimPrefix(envdVersion, "v")
	return semver.IsValid(envdVersion) && semver.Compare(envdVersion, "v0.0.0") != 0 &&
		semver.Build(envdVersion) != "+dirty" && !module.IsPseudoVersion(envdVersion) &&
		semver.Compare(envdVersion, minDesktopHostVersion) < 0
}

const desktopStreamInboundCapacity = 64

// newDesktopStream 为接入创建有界队列，流的生命周期随所属连接结束。
func newDesktopStream(connectionCtx context.Context, streamID uint32, outgoing chan<- outgoingFrame) *desktopStream {
	// 1. 派生可单独取消的流并保存收发队列。
	ctx, cancel := context.WithCancelCause(connectionCtx)
	return &desktopStream{
		streamID: streamID,
		ctx:      ctx,
		cancel:   cancel,
		inbound:  make(chan []byte, desktopStreamInboundCapacity),
		outgoing: outgoing,
		preview:  desktopwire.NewPreviewSender(ctx),
	}
}

// deliver 将已校验的桌面段投入接收队列；队列满时仅结束本流。
func (s *desktopStream) deliver(payload []byte) {
	// 1. 不等待接入任务读取队列。
	if s.ctx.Err() != nil {
		return
	}
	select {
	case s.inbound <- payload:
	default:
		s.cancel(&desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectionLost, Message: "desktop receive queue is full"})
	}
}

// Read 按到达顺序读出流字节；没有字节时等到下一段到达或流关闭。
func (s *desktopStream) Read(p []byte) (int, error) {
	// 1. 检查流是否结束，空缓冲不消费队列。
	if err := context.Cause(s.ctx); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	// 2. 读完上一段后才取下一段。
	for len(s.unread) == 0 {
		select {
		case s.unread = <-s.inbound:
		case <-s.ctx.Done():
			return 0, context.Cause(s.ctx)
		}
	}
	n := copy(p, s.unread)
	s.unread = s.unread[n:]
	return n, nil
}

// Write 按段复制流字节并提交给连接 writer，返回已入队的字节数。
func (s *desktopStream) Write(p []byte) (int, error) {
	// 1. 每段独立入队；队列满时等空位或流关闭。
	written := 0
	for written < len(p) {
		if err := context.Cause(s.ctx); err != nil {
			return written, err
		}
		end := written + min(len(p)-written, runtimeprotocol.MaxDesktopStreamPayload)
		frame := runtimeprotocol.EncodeDesktopStream(s.streamID, p[written:end])
		select {
		case s.outgoing <- outgoingFrame{payload: frame}:
			written = end
		case <-s.ctx.Done():
			return written, context.Cause(s.ctx)
		}
	}
	return written, nil
}

// Close 取消本流，不关闭共享连接或等待接入任务。
func (s *desktopStream) Close() error {
	// 1. 唤醒等待收发的流读写方。
	s.cancel(nil)
	return nil
}
