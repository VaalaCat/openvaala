package tools

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestGetCodeModeToolNames(t *testing.T) {
	data, err := os.ReadFile("testdata/code_mode_previews.json")
	if err != nil {
		t.Fatal(err)
	}
	var tests []struct {
		Name, Arguments string
		Names           []string
		SearchUsed      bool
	}
	if err := json.Unmarshal(data, &tests); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.Name, func(t *testing.T) {
			names, searchUsed := GetCodeModeToolNames(tt.Arguments)
			if !slices.Equal(names, tt.Names) || searchUsed != tt.SearchUsed {
				t.Fatalf("工具名 = %v, 使用搜索 = %v；预期 %v, %v", names, searchUsed, tt.Names, tt.SearchUsed)
			}
		})
	}
}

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
