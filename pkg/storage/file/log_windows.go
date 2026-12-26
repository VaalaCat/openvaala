//go:build windows

package file

// syncDirectory 在 Windows 上跳过目录同步。
func syncDirectory(string) error {
	// 1. 日志文件的同步由写入流程完成。
	return nil
}
