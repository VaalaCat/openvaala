//go:build !linux || android

package desktop

import (
	"context"

	"github.com/VaalaCat/openvaala/internal/desktopwire"
)

// getDesktopEnvironment 不覆盖本平台的原生会话环境。
func getDesktopEnvironment(ctx context.Context) (map[string]string, error) {
	return nil, nil
}

// runVirtualDesktop 返回本平台不支持私有 XFCE 的错误。
func runVirtualDesktop(ctx context.Context) error {
	return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorNotSupported, Message: "a virtual XFCE desktop is supported only on Linux"}
}
