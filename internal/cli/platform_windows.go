//go:build windows

package cli

import (
	"context"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

const errDataDirectoryLocked = windows.ERROR_LOCK_VIOLATION

// lockDataDir 尝试取得独占数据目录锁。
func lockDataDir(file *os.File) error {
	// 1. 非阻塞地锁定锁文件开头的一个字节。
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

// unlockDataDir 释放数据目录锁。
func unlockDataDir(file *os.File) error {
	// 1. 解锁文件开头的同一字节。
	return windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{})
}

// configureDetachedCmd 将后台服务放进独立的进程组。
func configureDetachedCmd(cmd *exec.Cmd) {
	// 1. 脱离原控制台，不打开新的窗口。
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW,
	}
}

// restartServeProcess 拉起新服务，将旧进程的退出交还给调用方。
func restartServeProcess(executablePath string, args, env []string) error {
	// 1. 沿用原参数、环境和标准流，启动失败时返回错误。
	command := exec.Command(executablePath, args[1:]...)
	command.Env = env
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Start(); err != nil {
		return err
	}
	// 2. 释放新进程句柄，旧服务正常返回并退出。
	_ = command.Process.Release()
	return nil
}

// openBrowserURL 启动默认浏览器打开地址。
func openBrowserURL(rawURL string) error {
	// 1. 使用系统 URL 处理程序打开地址，只等待启动结果。
	command := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", rawURL)
	if err := command.Start(); err != nil {
		return err
	}
	_ = command.Process.Release()
	return nil
}

// openBridgePipe 返回桥接使用的文件。
func openBridgePipe(file *os.File) (*os.File, error) {
	// 1. 保留原来的标准流文件句柄。
	return file, nil
}

// getInterruptibleInput 返回支持 Close 的标准输入。
func getInterruptibleInput(file *os.File) (*os.File, error) {
	// 1. 保留原来的标准输入文件句柄。
	return file, nil
}

// terminateProcess 结束子进程。
func terminateProcess(process *os.Process) error {
	// 1. 请求 Windows 结束进程。
	return process.Kill()
}

// forwardDesktopProcess 执行桌面宿主，继承标准流和退出状态。
func forwardDesktopProcess(ctx context.Context, host string, args []string) error {
	// 1. 使用当前环境执行宿主。
	cmd := exec.CommandContext(ctx, host, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
