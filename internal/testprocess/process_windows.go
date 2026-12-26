//go:build windows

package testprocess

import "golang.org/x/sys/windows"

// IsAlive 指定进程是否尚未退出？
func IsAlive(pid int) bool {
	// 1. 查看进程句柄是否还在等待退出信号。
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	result, err := windows.WaitForSingleObject(process, 0)
	return err == nil && result == uint32(windows.WAIT_TIMEOUT)
}
