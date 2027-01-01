//go:build !ios

package app

import (
	"github.com/VaalaCat/go-desktop/codec/video"
	"github.com/VaalaCat/go-desktop/codec/video/hwcodec"
)

// newRemoteDesktopVideoDecoder 提供桌面平台和 Android 的视频解码器。
func newRemoteDesktopVideoDecoder() video.Provider {
	// 1. 在桌面平台和 Android 探测硬件解码能力。
	return hwcodec.Provider{}
}
