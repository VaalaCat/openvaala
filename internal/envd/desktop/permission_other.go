//go:build !darwin || ios

package desktop

// requestDesktopPermissions 在其他平台不请求 macOS 权限。
func requestDesktopPermissions() {}
