//go:build ios || android

package app

import "github.com/VaalaCat/go-desktop/codec/video"

// newRemoteDesktopVideoDecoder 移动端不声明视频解码能力。
func newRemoteDesktopVideoDecoder() video.Provider {
	// 1. 保留无损和 JPEG 画面，不加载硬件解码器。
	return nil
}
