package app

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNativeUIBoundary 检查业务代码的弹层和动效入口，网页框选是绘制高亮而非弹层。
func TestNativeUIBoundary(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, pattern string }{{"overlay", `\bui\.Overlay\b`}, {"popup", `\b(ui\.(PopoverBase|DialogBase)|kit\.StylePopupPanel)\b|mygo/ui/mobile"`}, {"motion", `\bui\.(Animation|Transition|NewAnimated|ContentTransition)\b`}} {
		t.Run(tc.name, func(t *testing.T) {
			pattern := regexp.MustCompile(tc.pattern)
			for _, file := range files {
				if strings.HasSuffix(file, "_test.go") || file == "browser_selection.go" && tc.name == "overlay" {
					continue
				}
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				for i, line := range strings.Split(string(data), "\n") {
					if pattern.MatchString(line) {
						t.Errorf("%s:%d 请改用 Kit：%s", file, i+1, pattern.FindString(line))
					}
				}
			}
		})
	}
}
