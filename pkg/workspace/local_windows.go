//go:build windows

package workspace

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// localProcessImpl 持有本机进程、Job Object 和命令的输入输出。
type localProcessImpl struct {
	process windows.Handle
	// processLock 保护 job、terminated、console，序列化终止和终端尺寸调整。
	processLock sync.Mutex
	job         windows.Handle
	terminated  bool
	console     windows.Handle
	// terminalInput 仅在 TTY 下有值，Wait 关闭它和 ConPTY。
	terminalInput *os.File
	stdinWriter   *os.File
	stdinSource   io.Closer
	stdinCopied   chan struct{}
	outputs       []*localOutput
	outputCopies  sync.WaitGroup
	stopCancel    func() bool
}

// StartProcess 启动本机命令，接入输入输出并将进程树绑定到 Job Object。
func (w *localWorkspaceImpl) StartProcess(ctx context.Context, request *ProcessRequest) (_ Process, err error) {
	// 1. 检查目录、取消和 TTY 输入，选择程序及环境。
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
	program, args, rawCommandLine, err := getWindowsProcessCommand(request, w.opt.Shell)
	if err != nil {
		return nil, err
	}
	if request.Program != "" {
		program, err = lookUpLocalProgram(program, request.Directory, slices.Concat(w.opt.Environment, request.Env))
		if err != nil {
			return nil, err
		}
	}
	command := exec.CommandContext(ctx, program, args...)
	command.Dir, command.Env = request.Directory, w.opt.Environment
	if len(request.Env) != 0 {
		if command.Env == nil {
			command.Env = os.Environ()
		}
		command.Env = append(slices.Clone(command.Env), request.Env...)
	}
	if command.Err != nil {
		return nil, command.Err
	}
	// 2. 创建 Job Object、准备启动参数与输入输出句柄。
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create process job: %w", err)
	}
	process := &localProcessImpl{job: job}
	defer func() {
		if err != nil {
			_ = windows.CloseHandle(job)
		}
	}()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, fmt.Errorf("set process job limits: %w", err)
	}
	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attributes.Delete()
	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = windows.InvalidHandle, windows.InvalidHandle, windows.InvalidHandle
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_SUSPENDED)
	var stdinReader, stdinWriter *os.File
	if input, ok := request.Stdin.(*os.File); ok {
		// 3. 仅继承本次复制的输入句柄，原文件仍由调用方管理。
		var inheritedInput windows.Handle
		var duplicateErr error
		raw, err := input.SyscallConn()
		if err != nil {
			return nil, err
		}
		if err := raw.Control(func(handle uintptr) {
			self := windows.CurrentProcess()
			duplicateErr = windows.DuplicateHandle(self, windows.Handle(handle), self, &inheritedInput, 0, true, windows.DUPLICATE_SAME_ACCESS)
		}); err != nil {
			return nil, err
		}
		if duplicateErr != nil {
			return nil, duplicateErr
		}
		stdinReader = os.NewFile(uintptr(inheritedInput), "process-stdin")
	} else {
		stdinReader, stdinWriter, err = newConsolePipe()
		if err != nil {
			return nil, err
		}
	}
	defer stdinReader.Close()
	stdoutReader, stdoutWriter, err := newConsolePipe()
	if err != nil {
		_ = stdinWriter.Close()
		return nil, err
	}
	defer stdoutWriter.Close()
	var stderrReader *os.File
	defer func() {
		if err != nil {
			closeFiles(stdinWriter, stdoutReader)
			if stderrReader != nil {
				_ = stderrReader.Close()
			}
			if process.console != 0 {
				windows.ClosePseudoConsole(process.console)
			}
		}
	}()
	if request.TTY {
		// 4. 创建 ConPTY，由它持有管道对端，不让子进程继承服务的控制台。
		if err := createPseudoConsole.Find(); err != nil {
			return nil, fmt.Errorf("ConPTY requires Windows 10 version 1809 or later: %w", err)
		}
		if err := windows.CreatePseudoConsole(getConsoleSize(request.Rows, request.Cols),
			windows.Handle(stdinReader.Fd()), windows.Handle(stdoutWriter.Fd()), 0, &process.console); err != nil {
			return nil, fmt.Errorf("create ConPTY: %w", err)
		}
		if err := setPseudoConsoleAttribute(attributes.List(), process.console); err != nil {
			return nil, fmt.Errorf("attach ConPTY: %w", err)
		}
		process.terminalInput = stdinWriter
	} else {
		// 5. 普通进程继承三条标准流，不打开控制台窗口。
		var stderrWriter *os.File
		stderrReader, stderrWriter, err = newConsolePipe()
		if err != nil {
			return nil, err
		}
		defer stderrWriter.Close()
		startup.StdInput = windows.Handle(stdinReader.Fd())
		startup.StdOutput = windows.Handle(stdoutWriter.Fd())
		startup.StdErr = windows.Handle(stderrWriter.Fd())
		inherited := []windows.Handle{startup.StdInput, startup.StdOutput, startup.StdErr}
		for _, handle := range inherited {
			if err := windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
				return nil, err
			}
		}
		if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherited[0]), uintptr(len(inherited))*unsafe.Sizeof(inherited[0])); err != nil {
			return nil, err
		}
		flags |= windows.CREATE_NO_WINDOW
	}
	// 6. 先创建挂起的进程，加入 Job Object 后才开始执行。
	if process.process, err = startWindowsProcess(command, rawCommandLine, &startup, flags, job, !request.TTY); err != nil {
		return nil, err
	}
	process.copyOutput(stdoutReader, request.Stdout)
	if !request.TTY {
		process.copyOutput(stderrReader, request.Stderr)
		if stdinWriter != nil && request.Stdin == nil {
			_ = stdinWriter.Close()
		} else if stdinWriter != nil {
			process.stdinWriter = stdinWriter
			process.stdinSource, _ = request.Stdin.(io.Closer)
			if process.stdinSource != nil {
				process.stdinCopied = make(chan struct{})
			}
			go func() {
				if process.stdinCopied != nil {
					defer close(process.stdinCopied)
				}
				defer stdinWriter.Close()
				_, _ = io.Copy(stdinWriter, request.Stdin)
			}()
		}
	}
	process.stopCancel = context.AfterFunc(ctx, func() { _ = process.Terminate() })
	return process, nil
}

// getWindowsProcessCommand 选择可执行文件、Shell 及其命令行参数。
func getWindowsProcessCommand(request *ProcessRequest, shells ...string) (program string, args []string, rawCommandLine string, err error) {
	// 1. Program 非空时直接使用指定的可执行文件和参数。
	if request.Program != "" {
		return request.Program, request.Args, "", nil
	}
	// 2. 启用首个可用的 Windows Shell，交互请求留空时不给命令参数。
	candidates := []string{"pwsh.exe", "powershell.exe", "cmd.exe"}
	if len(shells) != 0 && shells[0] != "" {
		candidates = shells
	}
	for _, shell := range candidates {
		program, err = exec.LookPath(shell)
		if err != nil {
			continue
		}
		interactive := request.TTY && request.Command == ""
		if strings.EqualFold(filepath.Base(program), "bash.exe") {
			if interactive {
				return program, nil, "", nil
			}
			return program, []string{"-c", request.Command}, "", nil
		}
		if strings.EqualFold(filepath.Base(program), "cmd.exe") {
			if interactive {
				return program, nil, "", nil
			}
			return program, nil, windows.EscapeArg(program) + ` /d /s /c "` + request.Command + `"`, nil
		}
		args = []string{"-NoLogo", "-NoProfile"}
		if !interactive {
			commandLine := request.Command
			if commandLine == "" {
				commandLine = "$null"
			}
			if !request.TTY {
				args = append(args, "-OutputFormat", "Text")
				commandLine = `[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; $OutputEncoding = [System.Text.Encoding]::UTF8; ` + commandLine
			}
			encoded := utf16.Encode([]rune(commandLine))
			bytes := make([]byte, 2*len(encoded))
			for i, unit := range encoded {
				binary.LittleEndian.PutUint16(bytes[2*i:], unit)
			}
			args = append(args, "-EncodedCommand", base64.StdEncoding.EncodeToString(bytes))
		}
		return program, args, "", nil
	}
	return "", nil, "", fmt.Errorf("no Windows shell found (pwsh.exe, powershell.exe, cmd.exe): %w", err)
}

// startWindowsProcess 创建进程、加入 Job Object 并恢复主线程。
func startWindowsProcess(command *exec.Cmd, rawCommandLine string, startup *windows.StartupInfoEx, flags uint32,
	job windows.Handle, inheritHandles bool) (_ windows.Handle, err error) {
	// 1. 编码程序路径、参数、目录和环境变量。
	program := command.Path
	if !filepath.IsAbs(program) {
		program = filepath.Join(command.Dir, program)
	}
	application, err := windows.UTF16PtrFromString(program)
	if err != nil {
		return 0, err
	}
	if rawCommandLine == "" {
		rawCommandLine = windows.ComposeCommandLine(command.Args)
	}
	commandLine, err := windows.UTF16PtrFromString(rawCommandLine)
	if err != nil {
		return 0, err
	}
	directory, err := windows.UTF16PtrFromString(command.Dir)
	if err != nil {
		return 0, err
	}
	environment, err := getWindowsEnvironmentBlock(command.Environ())
	if err != nil {
		return 0, err
	}
	// 2. 将挂起的进程加到 Job Object；加入或恢复失败时关闭进程和句柄。
	var info windows.ProcessInformation
	if err := windows.CreateProcess(application, commandLine, nil, nil, inheritHandles, flags,
		&environment[0], directory, &startup.StartupInfo, &info); err != nil {
		return 0, fmt.Errorf("start %s: %w", command.Path, err)
	}
	defer windows.CloseHandle(info.Thread)
	defer func() {
		if err != nil {
			_ = windows.TerminateProcess(info.Process, 1)
			_ = windows.CloseHandle(info.Process)
		}
	}()
	if err := windows.AssignProcessToJobObject(job, info.Process); err != nil {
		return 0, fmt.Errorf("assign process to job: %w", err)
	}
	if _, err := windows.ResumeThread(info.Thread); err != nil {
		return 0, fmt.Errorf("resume process: %w", err)
	}
	return info.Process, nil
}

// Wait 等待本机命令退出并清理进程树、终端与输出管道。
func (p *localProcessImpl) Wait() (int, error) {
	// 1. 获取退出码，停止取消回调，回收 Job Object 和主进程句柄。
	_, err := windows.WaitForSingleObject(p.process, windows.INFINITE)
	var code uint32
	if err == nil {
		err = windows.GetExitCodeProcess(p.process, &code)
	}
	p.stopCancel()
	_ = windows.CloseHandle(p.process)
	p.processLock.Lock()
	terminated := p.terminated
	if p.job != 0 {
		_ = windows.CloseHandle(p.job)
		p.job = 0
	}
	console := p.console
	p.console = 0
	p.processLock.Unlock()
	// 2. 关闭普通进程的输入转发管道，再排空终端和输出。
	if p.stdinWriter != nil {
		_ = p.stdinWriter.Close()
		if p.stdinSource != nil {
			_ = p.stdinSource.Close()
			<-p.stdinCopied
		}
	}
	consoleClosed := make(chan struct{})
	if console != 0 {
		go func() {
			defer close(consoleClosed)
			windows.ClosePseudoConsole(console)
			_ = p.terminalInput.Close()
		}()
	} else {
		close(consoleClosed)
	}
	for _, output := range p.outputs {
		output.finishProcess()
	}
	p.outputCopies.Wait()
	<-consoleClosed
	// 3. 已终止的进程返回 -1，否则返回 Windows 退出结果。
	if err != nil || terminated {
		return -1, err
	}
	return int(code), nil
}

// Terminate 关闭 Job Object 并终止进程树。
func (p *localProcessImpl) Terminate() error {
	// 1. 已回收的 Job Object 无需再处理，关闭成功后登记终止。
	p.processLock.Lock()
	defer p.processLock.Unlock()
	if p.job == 0 {
		return nil
	}
	if err := windows.CloseHandle(p.job); err != nil {
		return err
	}
	p.job, p.terminated = 0, true
	return nil
}

// Close 结束本机命令的进程树。
func (p *localProcessImpl) Close() error {
	// 1. 关闭进程的 Job Object。
	return p.Terminate()
}

// WriteTerminalInput 写入 ConPTY 的输入管道。
func (p *localProcessImpl) WriteTerminalInput(data []byte) (int, error) {
	// 1. 非 TTY 返回错误，否则将输入原样写入终端。
	if p.terminalInput == nil {
		return 0, ErrTTYInputUnsupported
	}
	return p.terminalInput.Write(data)
}

// ResizeTerminal 修改 ConPTY 的行列数。
func (p *localProcessImpl) ResizeTerminal(rows, cols uint16) error {
	// 1. 检查句柄仍有效，再修改终端尺寸。
	if p.terminalInput == nil {
		return ErrTTYInputUnsupported
	}
	p.processLock.Lock()
	defer p.processLock.Unlock()
	if p.console == 0 {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(p.console, getConsoleSize(rows, cols))
}

// copyOutput 复制进程输出，读完后关闭读端。
func (p *localProcessImpl) copyOutput(reader *os.File, writer io.Writer) {
	// 1. 在后台读到 EOF，nil 输出写入 io.Discard。
	output := &localOutput{file: reader}
	p.outputs = append(p.outputs, output)
	p.outputCopies.Go(func() {
		defer reader.Close()
		_, _ = io.Copy(getOutputWriter(writer), output)
	})
}

// GetLocalShells 列出 Windows 上可用的 shell。
func GetLocalShells() []string {
	var shells []string
	for _, shell := range []string{"pwsh.exe", "powershell.exe", "cmd.exe", filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe")} {
		if found, err := exec.LookPath(shell); err == nil {
			shells = append(shells, found)
		}
	}
	return shells
}
