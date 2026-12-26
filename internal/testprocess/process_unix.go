//go:build !windows

package testprocess

import "syscall"

// IsAlive 指定进程是否仍可接收信号？
func IsAlive(pid int) bool {
	// 1. 用信号 0 查询进程。
	return syscall.Kill(pid, 0) == nil
}
