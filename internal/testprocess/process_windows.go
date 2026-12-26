//go:build windows

package testprocess

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FindServeProcesses 查找由指定测试程序启动且仍存活的进程。
func FindServeProcesses(binary string) ([]byte, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var matches strings.Builder
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), filepath.Base(binary)) {
			continue
		}
		process, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
		if openErr != nil {
			continue
		}
		var name [32768]uint16
		size := uint32(len(name))
		queryErr := windows.QueryFullProcessImageName(process, 0, &name[0], &size)
		windows.CloseHandle(process)
		if queryErr == nil && strings.EqualFold(filepath.Clean(windows.UTF16ToString(name[:size])), filepath.Clean(binary)) {
			fmt.Fprintf(&matches, "%d %s\n", entry.ProcessID, binary)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return []byte(matches.String()), nil
}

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
