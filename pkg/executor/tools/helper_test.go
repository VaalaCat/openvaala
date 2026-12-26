package tools

import (
	"testing"
)

// TestIsExtensionGroupPattern 验证只有未转义、不在方括号里的 (? 才算扩展分组。
func TestIsExtensionGroupPattern(t *testing.T) {
	// 1. 准备内联标记、命名分组、转义的括号和方括号里的括号。
	tests := []*struct {
		name    string
		pattern string
		want    bool
	}{
		{name: "inline_flag", pattern: `(?i)foo`, want: true},
		{name: "non_capturing_group", pattern: `a(?:b)`, want: true},
		{name: "plain_group", pattern: `(a|b)?`, want: false},
		{name: "escaped_open_paren", pattern: `Foo\(?`, want: false},
		{name: "inside_bracket", pattern: `[(?]`, want: false},
		{name: "after_escaped_backslash", pattern: `\\(?i)`, want: true},
	}
	// 2. 逐项核对。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isExtensionGroupPattern(tt.pattern); got != tt.want {
				t.Fatalf("isExtensionGroupPattern(%q) = %v, want %v", tt.pattern, got, tt.want)
			}
		})
	}
}
