package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func init() {
	// 1. 带参数时尝试接入父控制台；保留已经有效的标准输出和错误输出。
	if len(os.Args) == 1 {
		return
	}
	streams := [...]struct {
		id   uint32
		file **os.File
	}{{windows.STD_OUTPUT_HANDLE, &os.Stdout}, {windows.STD_ERROR_HANDLE, &os.Stderr}}
	valid := func(h windows.Handle) bool { return h != 0 && h != windows.InvalidHandle }
	before := [2]windows.Handle{}
	for i, stream := range streams {
		before[i], _ = windows.GetStdHandle(stream.id)
	}
	if valid(before[0]) && valid(before[1]) {
		return
	}
	attach := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	if ok, _, _ := attach.Call(uintptr(^uint32(0))); ok == 0 {
		return
	}
	for i, stream := range streams {
		if valid(before[i]) {
			_ = windows.SetStdHandle(stream.id, before[i])
		} else if h, _ := windows.GetStdHandle(stream.id); valid(h) {
			*stream.file = os.NewFile(uintptr(h), "CONOUT$")
		}
	}
}
