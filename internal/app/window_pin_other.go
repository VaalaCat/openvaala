//go:build !linux && !ios && !android

package app

import "runtime"

// platformSupportsWindowPin 桌面系统支持置顶普通窗口吗？
func platformSupportsWindowPin() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "windows" }
