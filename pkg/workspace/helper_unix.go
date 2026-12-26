//go:build !windows

package workspace

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/creack/pty"
)

// newPollableTerminal 在 Linux 上把 PTY master 换成由运行时轮询的非阻塞文件。
func newPollableTerminal(terminal *os.File) (*os.File, error) {
	// 1. 非 Linux 返回原文件；Linux 在复制后关闭原文件，失败也关闭。
	if runtime.GOOS != "linux" {
		return terminal, nil
	}
	defer terminal.Close()
	// 2. 持 ForkLock 复制 fd，并设为 close-on-exec。
	syscall.ForkLock.RLock()
	fd, err := syscall.Dup(int(terminal.Fd()))
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	// 3. 设置非阻塞模式，再用 os.NewFile 登记运行时轮询。
	if err := syscall.SetNonblock(fd, true); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), terminal.Name()), nil
}

// setTerminalSize 在 PTY master 上设置行列数；经 SyscallConn 与 Close 同步，master 已关闭时返回错误，不改变文件的阻塞模式。
func setTerminalSize(terminal *os.File, size *pty.Winsize) error {
	// 1. 在 Control 持有 fd 期间调用 TIOCSWINSZ。
	connection, err := terminal.SyscallConn()
	if err != nil {
		return err
	}
	var ioctlErr error
	if err := connection.Control(func(fd uintptr) {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(size))); errno != 0 {
			ioctlErr = errno
		}
	}); err != nil {
		return err
	}
	return ioctlErr
}
