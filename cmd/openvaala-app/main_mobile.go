//go:build ios || android

package main

import (
	"context"
	"fmt"
	"github.com/VaalaCat/openvaala/internal/app"
	"os"
)

// main 从移动宿主启动统一窗口，不解析桌面命令行。
func main() {
	application, err := app.NewDesktop(&app.DesktopOpt{})
	if err == nil {
		err = application.Run(context.Background())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}
