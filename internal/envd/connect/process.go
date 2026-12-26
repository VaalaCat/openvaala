package connect

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// startProcess 登记本机进程，启动输入转发，结束时发送状态和输出 EOF。
func (s *envdSession) startProcess(ctx context.Context, local workspace.Workspace, params workspace.EnvdWorkspaceRequest, streams []envdlink.Stream) error {
	req := params.Process
	if req == nil || params.ProcessID == "" {
		return errors.New("missing envd process parameters")
	}
	if params.AllowedDirectory != "" {
		return fs.ErrPermission
	}
	count := 3
	if req.TTY {
		count = 2
	}
	if req.HasStdin {
		count++
	}
	if len(streams) != count || req.TTY && req.HasStdin {
		return errors.New("invalid envd process streams")
	}
	status, stdout := streams[0], streams[1]
	request := &workspace.ProcessRequest{Command: req.Command, Program: req.Program, Directory: req.Directory, Args: req.Args, Env: req.Env, TTY: req.TTY, Rows: req.Rows, Cols: req.Cols, Stdout: stdout}
	if !req.TTY {
		request.Stderr = streams[2]
	}
	var input envdlink.Stream
	var inputReader, inputWriter *os.File
	if req.HasStdin {
		input = streams[count-1]
		var err error
		inputReader, inputWriter, err = os.Pipe()
		if err != nil {
			return err
		}
		defer inputReader.Close()
		request.Stdin = inputReader
	}
	if _, err := os.Stat(request.Directory); err != nil {
		if inputReader != nil {
			inputWriter.Close()
		}
		return err
	}
	// 1. 先登记取消函数，stop 到达时即使还没有进程句柄也能生效。
	processCtx, cancelProcess := context.WithCancel(s.ctx)
	stopStartup := context.AfterFunc(ctx, cancelProcess)
	defer stopStartup()
	if ctx.Err() != nil {
		cancelProcess()
	}
	entry := &envdCommand{cancel: cancelProcess}
	s.mu.Lock()
	s.processes[params.ProcessID] = entry
	s.mu.Unlock()
	process, err := local.StartProcess(processCtx, request)
	if err != nil {
		cancelProcess()
		s.mu.Lock()
		delete(s.processes, params.ProcessID)
		s.mu.Unlock()
		if inputWriter != nil {
			_ = inputWriter.Close()
		}
		return err
	}
	s.mu.Lock()
	entry.process = process
	s.mu.Unlock()
	// 2. 进程已创建，取消立即停止它；正常退出后删除登记。
	s.tasks.Go(func() {
		defer cancelProcess()
		stop := context.AfterFunc(processCtx, func() { _ = process.Terminate() })
		defer stop()
		var inputDone chan struct{}
		if input != nil || req.TTY {
			inputDone = make(chan struct{})
			go func() {
				defer close(inputDone)
				if req.TTY {
					_, _ = io.Copy(processInput{process: process}, stdout)
				} else {
					defer inputWriter.Close()
					_, _ = io.Copy(inputWriter, input)
				}
			}()
		}
		code, err := process.Wait()
		s.mu.Lock()
		delete(s.processes, params.ProcessID)
		s.mu.Unlock()
		if input != nil {
			input.CloseWithError(io.ErrClosedPipe)
		}
		finishStream(stdout, nil)
		if !req.TTY {
			finishStream(streams[2], nil)
		}
		var result workspace.EnvdProcessStatus
		result.ExitCode = code
		if err != nil {
			result.Error = workspace.GetEnvdRemoteError(err)
		}
		_ = json.NewEncoder(status).Encode(result)
		finishStream(status, nil)
		if inputDone != nil {
			<-inputDone
		}
	})
	return nil
}

// envdCommand 保存已经登记的命令，可以在进程启动前取消。
type envdCommand struct {
	cancel  context.CancelFunc
	process workspace.Process
}

type processInput struct{ process workspace.Process }

func (i processInput) Write(p []byte) (int, error) { return i.process.WriteTerminalInput(p) }
