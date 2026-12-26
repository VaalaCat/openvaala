// hookpath 报告在工作区缓存目录中启动的 Hook 路径。
package main

import (
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	// 1. 插件模式同时核对插件根目录环境变量。
	path, err := os.Executable()
	if err != nil || (len(os.Args) == 2 && os.Getenv("OPENVAALA_PLUGIN_ROOT") != filepath.Dir(path)) {
		os.Exit(1)
	}
	fmt.Print("hook executable: " + path)
}
