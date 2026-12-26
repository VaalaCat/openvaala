//go:build windows

package workspace

import (
	"os"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const localNonblock = 0

var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	createPseudoConsole       = kernel32.NewProc("CreatePseudoConsole")
	updateProcThreadAttribute = kernel32.NewProc("UpdateProcThreadAttribute")
)

// syncDirectory 在 Windows 上不做目录同步。
func syncDirectory(*os.Root, string) error {
	// 1. 文件同步已在关闭文件前完成。
	return nil
}

// getConsoleSize 将终端行列数转换为 ConPTY 坐标。
func getConsoleSize(rows, cols uint16) windows.Coord {
	// 1. 按默认尺寸补齐零值，将行列数限制在 COORD 的正数范围。
	rows, cols = getTerminalSize(rows, cols)
	return windows.Coord{X: int16(min(cols, 0x7fff)), Y: int16(min(rows, 0x7fff))}
}

// newConsolePipe 创建供 ConPTY 或子进程使用的同步管道。
func newConsolePipe() (*os.File, *os.File, error) {
	// 1. 创建不继承的管道，将读写端交给 os.File 管理。
	var reader, writer windows.Handle
	if err := windows.CreatePipe(&reader, &writer, nil, 0); err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(reader), "process-pipe-read"), os.NewFile(uintptr(writer), "process-pipe-write"), nil
}

// setPseudoConsoleAttribute 将 ConPTY 接入进程启动属性。
func setPseudoConsoleAttribute(list *windows.ProcThreadAttributeList, console windows.Handle) error {
	// 1. 将 HPCON 本身作为属性值传入，而不是传入存放 HPCON 的地址。
	result, _, err := updateProcThreadAttribute.Call(uintptr(unsafe.Pointer(list)), 0,
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, uintptr(console), unsafe.Sizeof(console), 0, 0)
	if result == 0 {
		return err
	}
	return nil
}

// getWindowsEnvironmentBlock 编码 CreateProcess 所需的 UTF-16 环境块。
func getWindowsEnvironmentBlock(environment []string) ([]uint16, error) {
	// 1. 按不区分大小写的变量名排序并编码，以两个 NUL 结束。
	slices.SortFunc(environment, func(a, b string) int {
		return strings.Compare(strings.ToUpper(a), strings.ToUpper(b))
	})
	block := make([]uint16, 0)
	for _, entry := range environment {
		encoded, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, err
		}
		block = append(block, encoded...)
	}
	if len(block) == 0 {
		block = append(block, 0)
	}
	return append(block, 0), nil
}
