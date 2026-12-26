//go:build !windows

package testprocess

import (
	"errors"
	"os/exec"
	"regexp"
	"syscall"
)

// FindServeProcesses 查找由指定测试程序启动的 serve 进程。
func FindServeProcesses(binary string) ([]byte, error) {
	output, err := exec.Command("pgrep", "-af", "^"+regexp.QuoteMeta(binary)+" .*serve").Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil, nil
	}
	return output, err
}

// IsAlive 指定进程是否仍可接收信号？
func IsAlive(pid int) bool {
	// 1. 用信号 0 查询进程。
	return syscall.Kill(pid, 0) == nil
}
