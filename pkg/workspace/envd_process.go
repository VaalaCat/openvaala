package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/google/uuid"
)

type envdProcess struct {
	workspace          *envdWorkspaceImpl
	id                 string
	tty                bool
	streams            []envdlink.Stream
	input              envdlink.Stream
	link               envdlink.Link
	startupUnconfirmed bool
	done               chan struct{}
	requestCtx         context.Context
	cancelRequests     context.CancelFunc
	status             EnvdProcessStatus
	err                error
}

// StartProcess 发送启动请求并接入独立的输入、输出及状态流。
func (w *envdWorkspaceImpl) StartProcess(ctx context.Context, request *ProcessRequest) (Process, error) {
	capabilities, _ := w.opt.Connection.GetCapabilities()
	if capabilities != nil && (!slices.Contains(capabilities, defs.ExecutorCapabilityCommand) || request.TTY && !slices.Contains(capabilities, defs.ExecutorCapabilityTerminal)) {
		return nil, fs.ErrPermission
	}
	// 1. 对托管的浏览器命令使用当前 browser 权限。
	program := strings.ToLower(request.Program)
	if i := strings.LastIndexAny(program, `/\`); i >= 0 {
		program = program[i+1:]
	}
	if capabilities != nil && strings.TrimSuffix(program, ".exe") == "agent-browser" && !slices.Contains(capabilities, defs.ExecutorCapabilityBrowser) {
		return nil, fs.ErrPermission
	}
	if request.TTY && request.Stdin != nil {
		return nil, ErrTTYStdinUnsupported
	}
	environment := slices.Clone(request.Env)
	if w.opt.BrowserSessionName != "" {
		environment = append(environment, "AGENT_BROWSER_SESSION="+w.opt.BrowserSessionName)
	}
	process := &envdProcess{workspace: w, id: uuid.NewString(), tty: request.TTY, done: make(chan struct{})}
	params, _ := json.Marshal(EnvdWorkspaceRequest{RootDirectory: w.opt.RootDirectory, ProcessID: process.id, Process: &EnvdProcessRequest{
		Command: request.Command, Program: request.Program, Directory: request.Directory, Shell: w.opt.Connection.GetShell(), Args: request.Args, Env: environment, TTY: request.TTY, HasStdin: request.Stdin != nil, Rows: request.Rows, Cols: request.Cols,
	}})
	var processLink envdlink.Link
	_, err := w.opt.Connection.Call(ctx, func(link envdlink.Link) *envdlink.Request {
		processLink = link
		priority := envdlink.P1
		if request.TTY {
			priority = envdlink.P0
		}
		streams := []envdlink.Stream{
			link.OpenStream(envdlink.StreamOpt{Priority: envdlink.P0, IsResumable: true}),
			link.OpenStream(envdlink.StreamOpt{Priority: priority, IsResumable: true}),
		}
		if !request.TTY {
			streams = append(streams, link.OpenStream(envdlink.StreamOpt{Priority: priority, IsResumable: true}))
		}
		if request.Stdin != nil {
			streams = append(streams, link.OpenStream(envdlink.StreamOpt{Priority: priority, IsResumable: true}))
		}
		process.streams = streams
		return &envdlink.Request{Method: "start", Params: params, Streams: streams, AbandonPolicy: envdlink.AbandonKeepReceived}
	})
	if ctx.Err() != nil && (err == nil || errors.Is(err, context.Cause(ctx))) {
		stopParams, _ := json.Marshal(EnvdWorkspaceRequest{ProcessID: process.id})
		_, _ = processLink.Call(ctx, &envdlink.Request{Method: "stop", Params: stopParams, AbandonPolicy: envdlink.AbandonSend})
		err = context.Cause(ctx)
	}
	var offline *envdlink.OfflineError
	if err != nil && (!errors.As(err, &offline) || !offline.IsSent) {
		for _, stream := range process.streams {
			stream.CloseWithError(err)
		}
		return nil, resolveEnvdError(err)
	}
	process.link = processLink
	process.requestCtx, process.cancelRequests = context.WithCancel(context.Background())
	process.startupUnconfirmed = offline != nil
	if request.TTY {
		process.input = process.streams[1]
	}
	if request.Stdin != nil {
		process.input = process.streams[len(process.streams)-1]
	}
	go process.readOutput(request)
	return process, nil
}

// readOutput 持续消费输出，收完状态和输出后结束远程进程对象。
func (p *envdProcess) readOutput(request *ProcessRequest) {
	defer close(p.done)
	var outputs sync.WaitGroup
	var outputErr error
	var firstOutputError sync.Once
	for i, writer := range []io.Writer{request.Stdout, request.Stderr} {
		if i == 1 && request.TTY {
			break
		}
		stream := p.streams[i+1]
		if writer == nil {
			writer = io.Discard
		}
		outputs.Go(func() {
			if _, err := io.Copy(writer, stream); err != nil {
				firstOutputError.Do(func() { outputErr = err })
				stream.CloseWithError(err)
			}
		})
	}
	if request.Stdin != nil {
		go func() {
			_, err := io.Copy(p.input, request.Stdin)
			if err != nil {
				p.input.CloseWithError(err)
			} else {
				_ = p.input.CloseWrite()
			}
		}()
	}
	p.err = resolveEnvdError(json.NewDecoder(p.streams[0]).Decode(&p.status))
	if p.err == nil && p.status.Error != nil {
		p.err = resolveEnvdError(p.status.Error)
	}
	outputs.Wait()
	if p.err == nil {
		p.err = resolveEnvdError(outputErr)
	}
	for _, stream := range p.streams {
		_ = stream.CloseWrite()
	}
	if input, ok := request.Stdin.(io.Closer); ok {
		_ = input.Close()
	}
}

type envdCommandNotStarted struct{ executorID string }

func (e *envdCommandNotStarted) Error() string {
	return fmt.Sprintf("%s was offline; the command was not started", e.executorID)
}

// IsEnvdCommandEnd 是否为 envd 已确定的命令终态？
func IsEnvdCommandEnd(err error) bool {
	var ended *envdlink.MachineEndedError
	var notStarted *envdCommandNotStarted
	return errors.As(err, &ended) || errors.As(err, &notStarted)
}

// GetEnvdProcessNotices 返回当前断线状态及未确认启动的说明。
func GetEnvdProcessNotices(process Process) (notice, startup string) {
	p, ok := process.(*envdProcess)
	if !ok || p.link.GetDisconnectedAt().IsZero() {
		return "", ""
	}
	id := p.workspace.opt.Connection.GetExecutorID()
	notice = fmt.Sprintf("%s is disconnected and reconnecting. This is the state before the disconnect; the command may still be running or may have finished. Missed output will be available after reconnecting.", id)
	if p.startupUnconfirmed {
		startup = fmt.Sprintf("%s disconnected while the command was being started. It may or may not have started. Its state will be available after reconnecting.", id)
	}
	return notice, startup
}

func (p *envdProcess) Wait() (int, error) {
	<-p.done
	if p.err != nil {
		if errors.Is(p.err, envdlink.ErrNotExecuted) {
			return -1, &envdCommandNotStarted{executorID: p.workspace.opt.Connection.GetExecutorID()}
		}
		return -1, p.err
	}
	return p.status.ExitCode, nil
}

// Close 放手本地管道并将停止留在原 Link 的发送队列中。
func (p *envdProcess) Close() error {
	// 1. 提交停止请求，不等待回复。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := p.stop(ctx)
	if errors.Is(err, context.Canceled) {
		err = nil
	}
	// 2. 解除本地复制和 Wait 对远端进程的等待。
	p.cancelRequests()
	for _, stream := range p.streams {
		stream.CloseWithError(io.ErrClosedPipe)
	}
	return err
}

// Terminate 提交停止并等待机器确认收到。
func (p *envdProcess) Terminate() error {
	ctx, cancel := context.WithTimeout(p.requestCtx, time.Minute)
	defer cancel()
	return p.stop(ctx)
}

func (p *envdProcess) stop(ctx context.Context) error {
	// 1. 在原 Link 提交停止请求，调用方不等时请求仍保留在队列中。
	params, _ := json.Marshal(EnvdWorkspaceRequest{ProcessID: p.id})
	_, err := p.link.Call(ctx, &envdlink.Request{Method: "stop", Params: params, AbandonPolicy: envdlink.AbandonSend})
	return err
}

// IsEnvdProcess 进程是不是运行在反向机器上？
func IsEnvdProcess(process Process) bool {
	_, ok := process.(*envdProcess)
	return ok
}
func (p *envdProcess) WriteTerminalInput(data []byte) (int, error) {
	if !p.tty {
		return 0, ErrTTYInputUnsupported
	}
	return p.input.Write(data)
}

// WriteConfirmedTerminalInput 等到 PTY 确认写入；面板输入仍直接使用流。
func WriteConfirmedTerminalInput(ctx context.Context, process Process, data []byte) (int, error) {
	// 1. 普通进程直接写；envd 命令的请求只发给启动它的 Link。
	p, ok := process.(*envdProcess)
	if !ok {
		return process.WriteTerminalInput(data)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(p.requestCtx, cancel)
	defer stop()
	params, _ := json.Marshal(EnvdWorkspaceRequest{ProcessID: p.id})
	reply, err := p.link.Call(ctx, &envdlink.Request{Method: "write_stdin", Params: params, Body: data, AbandonPolicy: envdlink.AbandonKeepReceived})
	if err != nil {
		return 0, resolveEnvdError(err)
	}
	// 2. 保留已写入的字节数和远端错误。
	var result EnvdTerminalWriteResult
	if err := json.Unmarshal(reply.Body, &result); err != nil {
		return 0, err
	}
	if result.Error != nil {
		return result.Count, resolveEnvdError(result.Error)
	}
	return result.Count, nil
}
func (p *envdProcess) ResizeTerminal(rows, cols uint16) error {
	if !p.tty {
		return ErrTTYInputUnsupported
	}
	ctx, cancel := context.WithTimeout(p.requestCtx, 30*time.Second)
	defer cancel()
	_, err := p.workspace.call(ctx, "resize", EnvdWorkspaceRequest{ProcessID: p.id, Rows: rows, Cols: cols}, nil, nil)
	return err
}
