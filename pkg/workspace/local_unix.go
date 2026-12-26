//go:build !windows

package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"

	"github.com/creack/pty"
)

const localNonblock = syscall.O_NONBLOCK

// StartProcess 启动独立进程组中的本机命令，接入输入输出。
func (w *localWorkspaceImpl) StartProcess(ctx context.Context, request *ProcessRequest) (Process, error) {
	// 1. 检查取消、TTY 输入和工作目录。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.opt.DisableLocalExec {
		return nil, errors.New("local process execution is disabled on this device")
	}
	if request.TTY && request.Stdin != nil {
		return nil, ErrTTYStdinUnsupported
	}
	if info, err := os.Stat(request.Directory); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("process directory %s is not a directory", request.Directory)
	}
	// 2. 选择可执行文件或 Shell，设置工作目录及环境。
	var command *exec.Cmd
	if request.Program != "" {
		environment := slices.Concat(w.opt.Environment, request.Env)
		program, err := lookUpLocalProgram(request.Program, request.Directory, environment)
		if err != nil {
			return nil, err
		}
		command = exec.CommandContext(ctx, program, request.Args...)
		command.Cancel = nil
	} else {
		commandLine := request.Command
		if commandLine == "" && request.TTY {
			commandLine = terminalShellCommand
		}
		shell := w.opt.Shell
		if shell == "" {
			shell = "bash"
		}
		command = exec.Command(shell, "-c", commandLine)
	}
	command.Dir = request.Directory
	command.Env = w.opt.Environment
	if len(request.Env) != 0 || request.TTY {
		if command.Env == nil {
			command.Env = os.Environ()
		}
		command.Env = append(slices.Clone(command.Env), request.Env...)
	}
	process := &localProcessImpl{command: command}
	// 3. TTY 在新会话启动 PTY，接入终端输入输出。
	if request.TTY {
		command.Env = append(command.Env, "TERM=xterm-256color", "COLORTERM=truecolor")
		rows, cols := getTerminalSize(request.Rows, request.Cols)
		terminal, err := pty.StartWithSize(command, &pty.Winsize{Rows: rows, Cols: cols})
		if err != nil {
			return nil, err
		}
		if process.terminal, err = newPollableTerminal(terminal); err != nil {
			_ = process.Terminate()
			_ = command.Wait()
			return nil, err
		}
		process.copyOutput(process.terminal, request.Stdout)
		return process, nil
	}
	// 4. 非 TTY 设置独立进程组，用管道分别复制 stdout 和 stderr。
	command.Stdin = request.Stdin
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stderr, stderrWriter, err := os.Pipe()
	if err != nil {
		closeFiles(stdout, stdoutWriter)
		return nil, err
	}
	command.Stdout = stdoutWriter
	command.Stderr = stderrWriter
	err = command.Start()
	closeFiles(stdoutWriter, stderrWriter)
	if err != nil {
		closeFiles(stdout, stderr)
		return nil, err
	}
	process.copyOutput(stdout, request.Stdout)
	process.copyOutput(stderr, request.Stderr)
	return process, nil
}

// syncDirectory 同步并关闭目录句柄。
func syncDirectory(root *os.Root, directory string) error {
	// 1. 按目录打开目标，调用 Sync 并合并关闭错误。
	handle, err := root.OpenFile(directory, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	return errors.Join(handle.Sync(), handle.Close())
}

// localProcessImpl 保存本机进程、输出读端和复制任务。
type localProcessImpl struct {
	command *exec.Cmd
	// terminal 是 TTY 命令的 PTY master，非 TTY 时为 nil：WriteTerminalInput 写它，输出复制任务读它并在复制结束后关闭。
	// Linux 上它由运行时轮询，关闭会打断程序没读走的写入。
	terminal *os.File
	// 非 TTY 命令的输出读端由复制任务在退出时关闭，Wait 也可在排空超时时关闭。
	outputs      []*localOutput
	outputCopies sync.WaitGroup
}

// Wait 等待本机命令结束并返回退出结果。
func (p *localProcessImpl) Wait() (int, error) {
	// 1. 等待命令退出，结束进程组里还在运行的进程（失败不影响退出码），再等待输出复制结束。
	err := p.command.Wait()
	_ = p.Terminate()
	for _, output := range p.outputs {
		output.finishProcess()
	}
	p.outputCopies.Wait()
	// 2. 返回进程退出码；未取得进程退出状态时返回错误。
	var exitError *exec.ExitError
	if err != nil && !errors.As(err, &exitError) {
		return -1, err
	}
	return p.command.ProcessState.ExitCode(), nil
}

// Terminate 结束本机命令的整个进程组。
func (p *localProcessImpl) Terminate() error {
	// 1. 按负 PID 发送 SIGKILL，进程组已不存在的 ESRCH 错误按成功处理。
	err := syscall.Kill(-p.command.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// Close 结束本机命令的进程组。
func (p *localProcessImpl) Close() error {
	// 1. 调用 Terminate。
	return p.Terminate()
}

// ResizeTerminal 修改本机 TTY 命令的终端行列数。
func (p *localProcessImpl) ResizeTerminal(rows, cols uint16) error {
	// 1. 非 TTY 返回错误；否则在 PTY master 上设置新尺寸，内核向前台进程组发送 SIGWINCH；master 已关闭时返回错误。
	if p.terminal == nil {
		return ErrTTYInputUnsupported
	}
	rows, cols = getTerminalSize(rows, cols)
	return setTerminalSize(p.terminal, &pty.Winsize{Rows: rows, Cols: cols})
}

// WriteTerminalInput 写入本机命令的 TTY 终端。
func (p *localProcessImpl) WriteTerminalInput(data []byte) (int, error) {
	// 1. 非 TTY 返回错误；否则写入 PTY master，写满缓冲时等待读取，Linux 终端关闭后写入返回错误。
	if p.terminal == nil {
		return 0, ErrTTYInputUnsupported
	}
	return p.terminal.Write(data)
}

// copyOutput 后台复制本机命令的输出。
func (p *localProcessImpl) copyOutput(reader *os.File, writer io.Writer) {
	// 1. 选择输出 writer，启动复制任务并登记等待，复制结束后关闭读取端。
	writer = getOutputWriter(writer)
	output := &localOutput{file: reader}
	p.outputs = append(p.outputs, output)
	p.outputCopies.Go(func() {
		defer reader.Close()
		_, _ = io.Copy(writer, output)
	})
}

// GetLocalShells 列出本机可用的 shell。
func GetLocalShells() []string {
	if _, err := exec.LookPath("bash"); err == nil {
		return []string{"bash"}
	}
	return nil
}
