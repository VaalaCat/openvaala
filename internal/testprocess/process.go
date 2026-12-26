// Package testprocess 提供集成测试使用的子进程操作。
package testprocess

import "os"

// Kill 结束指定进程并关闭打开的进程句柄。
func Kill(pid int) error {
	// 1. 打开进程，发送终止请求。
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer process.Release()
	return process.Kill()
}
