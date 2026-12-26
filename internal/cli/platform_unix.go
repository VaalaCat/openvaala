//go:build !windows

package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

const errDataDirectoryLocked = syscall.EWOULDBLOCK

// lockDataDir 尝试取得独占数据目录锁。
func lockDataDir(file *os.File) error {
	// 1. 非阻塞地锁定文件。
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// unlockDataDir 释放数据目录锁。
func unlockDataDir(file *os.File) error {
	// 1. 解除文件上的锁。
	return syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
}

// configureDetachedCmd 将后台服务放进独立的会话组。
func configureDetachedCmd(cmd *exec.Cmd) {
	// 1. 为子进程设置 Setsid。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// restartServeProcess 用新服务替换当前进程。
func restartServeProcess(executablePath string, args, env []string) error {
	// 1. 使用原参数和环境替换进程映像。
	return syscall.Exec(executablePath, args, env)
}

// openBrowserURL 启动默认浏览器打开地址。
func openBrowserURL(rawURL string) error {
	// 1. macOS 用 open，其他系统用 xdg-open；只等待启动结果。
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	command := exec.Command(name, rawURL)
	if err := command.Start(); err != nil {
		return err
	}
	go func() { _ = command.Wait() }()
	return nil
}

// openBridgePipe 给继承的管道和 socket 创建可由 Close 中断的独立文件句柄。
func openBridgePipe(file *os.File) (*os.File, error) {
	// 1. 仅为管道、socket 和字符设备复制文件描述符。
	if file == nil {
		return nil, nil
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode()&(os.ModeNamedPipe|os.ModeSocket|os.ModeCharDevice) == 0 {
		return nil, nil
	}
	// 2. 复制并设置非阻塞，再交给 os.File 管理。
	fd, err := syscall.Dup(int(file.Fd()))
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(fd)
	if err := syscall.SetNonblock(fd, true); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), file.Name()), nil
}

// getInterruptibleInput 把管道和 socket 输入改成非阻塞文件，阻塞中的 Read 能被 Close 中断。
func getInterruptibleInput(file *os.File) (*os.File, error) {
	// 1. 不是管道和 socket 时原样返回。
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect stdin: %w", err)
	}
	if info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return file, nil
	}
	// 2. 把描述符设为非阻塞，用同一个描述符新建文件对象返回。
	if err := syscall.SetNonblock(int(file.Fd()), true); err != nil {
		return nil, fmt.Errorf("prepare stdin: %w", err)
	}
	return os.NewFile(file.Fd(), file.Name()), nil
}

// terminateProcess 通知子进程结束。
func terminateProcess(process *os.Process) error {
	// 1. 发送 SIGTERM。
	return process.Signal(syscall.SIGTERM)
}

// forwardDesktopProcess 执行桌面宿主，继承标准流和退出状态。
func forwardDesktopProcess(ctx context.Context, host string, args []string) error {
	// 1. 使用当前环境执行宿主。
	return syscall.Exec(host, append([]string{host}, args...), os.Environ())
}
