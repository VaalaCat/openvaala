package externalagent

import (
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/prompt"
)

// TestCleanExternalSessionTitle 检查不同标题格式中的宿主提示去除规则。
func TestCleanExternalSessionTitle(t *testing.T) {
	const title = "你是谁"
	full := prompt.FormatSessionInfo(defs.Session{ID: defs.NewSessionID()})
	for _, tt := range []struct{ name, input, want string }{
		{"完整块", title + "\n\n" + full, title},
		{"单行块", title + "  " + strings.ReplaceAll(full, "\n", " "), title},
		{"残缺块", title + "  <openvaala-session-info> <session_id", title},
		{"没有提示", "  " + title + "  ", "  " + title + "  "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := CleanExternalSessionTitle(tt.input); got != tt.want {
				t.Fatalf("title = %q, want %q", got, tt.want)
			}
		})
	}
}
