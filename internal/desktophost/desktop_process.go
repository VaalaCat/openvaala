package desktophost

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

const (
	desktopProcessExitTimeout       = 5 * time.Second
	desktopProcessForceCloseTimeout = time.Second
	desktopProcessStderrLineLimit   = 16 << 10
)

// LocalProcessRequest 通过本机可执行文件启动现有的桌面采集命令。
func LocalProcessRequest(version uint32) (workspace.ProcessRequest, error) {
	executable, err := os.Executable()
	if err != nil {
		return workspace.ProcessRequest{}, &desktopwire.DesktopError{Code: desktopwire.DesktopErrorConnectFailed, Message: "could not locate local executable: " + err.Error()}
	}
	return workspace.ProcessRequest{Program: executable, Args: []string{"envd", "desktop", "stdio", "--session-version", strconv.FormatUint(uint64(version), 10)}}, nil
}

// RunProcess 把独占工作区中的进程接到桌面流，转发输入输出并等待进程收尾。
func RunProcess(ctx context.Context, ws workspace.Workspace, request workspace.ProcessRequest, stream io.ReadWriteCloser, preview desktopwire.DesktopPreview) error {
	// 1. 用文件管道接 stdin，用 Go 管道接 stdout；启动失败时关闭流和工作区。
	closeWorkspace := sync.OnceValue(ws.Close)
	defer closeWorkspace()
	stdinReader, stdinWriter, err := os.Pipe()
	if err != nil {
		_ = stream.Close()
		return err
	}
	stdoutReader, stdoutWriter := io.Pipe()
	logger := telemetry.GetLogger(ctx)
	versionReporter, _ := stream.(desktopwire.DesktopHostVersionReporter)
	stderr := &desktopProcessStderr{logger: logger, versionReporter: versionReporter}
	startupClosed := make(chan struct{})
	stopStartupClose := context.AfterFunc(ctx, func() {
		defer close(startupClosed)
		_ = closeWorkspace()
	})
	request.Directory = ws.GetRootDirectory()
	request.Stdin, request.Stdout, request.Stderr = stdinReader, stdoutWriter, stderr
	launch := time.Now()
	slowLaunch := time.AfterFunc(10*time.Second, func() {
		if ctx.Err() == nil {
			logger.Info("desktop startup waiting", "stage", "process_start", "elapsed_ms", time.Since(launch).Milliseconds())
		}
	})
	process, err := ws.StartProcess(ctx, &request)
	slowLaunch.Stop()
	if !stopStartupClose() {
		<-startupClosed
	}
	logger.Debug("desktop process started", "process_start_ms", time.Since(launch).Milliseconds())
	if err != nil {
		_ = stdinReader.Close()
		_ = stdinWriter.Close()
		_ = stdoutReader.Close()
		_ = stdoutWriter.Close()
		_ = stream.Close()
		logger.Warn("start desktop process failed", "error", err)
		return &desktopwire.DesktopError{
			Code:    desktopwire.DesktopErrorConnectFailed,
			Message: "could not start desktop process: " + err.Error(),
		}
	}

	// 2. 启动两路复制和唯一的 Wait；先公布退出结果，再结束两个管道端点。
	var tasks sync.WaitGroup
	stdinCopied, stdoutCopied, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var exitCode int
	var waitErr error
	pipeCtx, cancelPipe := context.WithCancel(ctx)
	defer cancelPipe()
	stdin := &desktopwire.Writer{Out: stdinWriter}
	if preview != nil {
		tasks.Go(func() { _ = stdin.WritePreviewCredits(pipeCtx, preview) })
	}
	tasks.Go(func() {
		defer close(stdinCopied)
		_, _ = io.Copy(stdin, stream)
		_ = stdinWriter.Close()
	})
	// 可靠画面忙时仍读取独立的小图。队列总上限为 16 MiB。
	control := make(chan []byte, 512)
	tasks.Go(func() {
		defer close(control)
		for {
			kind, data, err := desktopwire.Read(stdoutReader)
			if err != nil {
				return
			}
			switch kind {
			case desktopwire.Preview:
				if preview != nil {
					preview.ForwardPreview(data)
				}
			case desktopwire.Control:
				select {
				case control <- data:
				case <-pipeCtx.Done():
					return
				}
			default:
				return
			}
		}
	})
	tasks.Go(func() {
		defer close(stdoutCopied)
		for data := range control {
			if _, err := stream.Write(data); err != nil {
				return
			}
		}
	})
	tasks.Go(func() {
		exitCode, waitErr = process.Wait()
		if len(stderr.partialLine) != 0 {
			stderr.handleLine(stderr.partialLine)
		}
		close(exited)
		_ = stdoutWriter.Close()
		_ = stdinReader.Close()
	})

	// 3. 进程先退出时排完最后的 stdout；客户端断开或复制先结束时关闭流和管道。
	select {
	case <-exited:
	case <-stdinCopied:
	case <-stdoutCopied:
	case <-ctx.Done():
	}
	select {
	case <-exited:
		select {
		case <-stdoutCopied:
		case <-ctx.Done():
		}
	default:
	}
	cancelPipe()
	_ = stdinWriter.Close()
	_ = stdoutReader.Close()
	_ = stream.Close()

	// 4. 等待进程自行退出；超时后先登记强关工作区，再尝试终止进程。
	timer := time.NewTimer(desktopProcessExitTimeout)
	defer timer.Stop()
	select {
	case <-exited:
	case <-timer.C:
		workspaceClosed := make(chan struct{})
		forceClose := time.AfterFunc(desktopProcessForceCloseTimeout, func() {
			defer close(workspaceClosed)
			_ = closeWorkspace()
		})
		if err := process.Terminate(); err != nil {
			logger.Warn("terminate desktop process failed", "error", err)
			_ = process.Close()
		}
		<-exited
		if !forceClose.Stop() {
			<-workspaceClosed
		}
	}
	tasks.Wait()

	// 5. 优先返回进程报告的错误，再按退出码区分缺少 envd 和连接断开。
	if waitErr != nil {
		logger.Debug("wait for desktop process", "error", waitErr)
	}
	if stderr.desktopError != nil {
		return stderr.desktopError
	}
	if exitCode == 127 {
		return &desktopwire.DesktopError{
			Code:           desktopwire.DesktopErrorEnvdMissing,
			Message:        "openvaala-envd not found",
			InstallCommand: defs.GetEnvdInstallCommand(defs.GetBuildVersion()),
		}
	}
	return &desktopwire.DesktopError{
		Code:    desktopwire.DesktopErrorConnectionLost,
		Message: "desktop connection lost",
	}
}

// desktopProcessStderr 逐行接收 stderr 并保存进程报告的桌面错误；进程 Wait 后才读取结果。
type desktopProcessStderr struct {
	logger          *slog.Logger
	versionReporter desktopwire.DesktopHostVersionReporter
	partialLine     []byte
	discardLine     bool
	desktopError    *desktopwire.DesktopError
}

// Write 处理完整的 stderr 行，保留不足一行的字节到下一次写入。
func (s *desktopProcessStderr) Write(p []byte) (int, error) {
	// 1. 只保留未超限的行；超限后丢到下一次换行。
	n := len(p)
	for len(p) > 0 {
		part, rest, newline := bytes.Cut(p, []byte{'\n'})
		if !s.discardLine {
			if len(part) > desktopProcessStderrLineLimit-len(s.partialLine) {
				s.partialLine = s.partialLine[:0]
				s.discardLine = true
			} else {
				s.partialLine = append(s.partialLine, part...)
			}
		}
		if newline {
			if !s.discardLine {
				s.handleLine(s.partialLine)
			}
			s.partialLine = s.partialLine[:0]
			s.discardLine = false
		}
		p = rest
	}
	return n, nil
}

// handleLine 交付宿主版本、保存桌面错误，其余内容记入日志。
func (s *desktopProcessStderr) handleLine(line []byte) {
	// 1. 每次接入只交付第一条版本信息。
	if data, ok := bytes.CutPrefix(line, []byte(desktopwire.ProcessVersionPrefix)); ok {
		if version, path, ok := bytes.Cut(data, []byte{'\t'}); ok && s.versionReporter != nil {
			s.versionReporter.ReportDesktopHostVersion(string(version), string(path))
			s.versionReporter = nil
		}
		return
	}
	// 2. 保留有错误码的结构化行及原文，只接受产品提供的安装命令。
	if data, ok := bytes.CutPrefix(line, []byte(desktopwire.ProcessErrorPrefix)); ok {
		var desktopErr desktopwire.DesktopError
		if json.Unmarshal(data, &desktopErr) == nil && desktopErr.Code != "" {
			desktopErr.SanitizeInstallCommand()
			s.desktopError = &desktopErr
			return
		}
	}
	s.logger.Debug("desktop process stderr", "line", string(line))
}
