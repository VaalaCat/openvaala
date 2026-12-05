package tools_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor/tools"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// TestEditFile 验证多项替换只提交一次、容错匹配及失败时不写盘。
func TestEditFile(t *testing.T) {
	// 1. 列出匹配级别、歧义、目标路径及顺序执行用例。
	tests := []struct {
		name, path, original, edits, expected, code, message string
		replacements                                         int
	}{
		{"exact", "note.txt", "one and two\n", `[{"old_text":"one","new_text":"1"}]`, "1 and two\n", "", "", 1},
		{"sequence", "note.txt", "one two\n", `[{"old_text":"one","new_text":"first"},{"old_text":"first two","new_text":"done"}]`, "done\n", "", "", 2},
		{"missing second", "note.txt", "one two\n", `[{"old_text":"one","new_text":"first"},{"old_text":"missing","new_text":"done"}]`, "one two\n", "edit_failed", `edit 2 of 2: old_text not found in "note.txt"; no changes were written. Call read_file to verify the current file content and retry.`, 0},
		{"CRLF", "note.txt", "head\r\none\r\ntwo\r\ntail\r\n", `[{"old_text":"one\ntwo","new_text":"1\n2\n3"}]`, "head\r\n1\r\n2\r\n3\r\ntail\r\n", "", "", 1},
		{"CRLF leading newline", "note.txt", "A\r\nB\r\n", `[{"old_text":"\nB","new_text":"\nC"}]`, "A\r\nC\r\n", "", "", 1},
		{"CRLF remove leading newline", "note.txt", "A\r\nB\r\n", `[{"old_text":"\nB","new_text":"C"}]`, "AC\r\n", "", "", 1},
		{"CRLF input LF file", "note.txt", "head\none\ntwo\n", `[{"old_text":"one\r\ntwo","new_text":"1\r\n2"}]`, "head\n1\n2\n", "", "", 1},
		{"trailing whitespace", "note.txt", "head\none \t\ntwo\t\ntail\n", `[{"old_text":"one\ntwo","new_text":"both"}]`, "head\nboth\ntail\n", "", "", 1},
		{"empty line", "note.txt", "first\n\nlast\n", `[{"old_text":"  ","new_text":"---"}]`, "first\n---\nlast\n", "", "", 1},
		{"consecutive blank lines", "note.txt", "first\n\n\nlast\n", `[{"old_text":"  \n","new_text":"---\n","replace_all":true}]`, "first\n---\n---\nlast\n", "", "", 2},
		{"common indent", "note.txt", "head\n    one:\n      two\n    three  \ntail\n", `[{"old_text":"one:\n  two\nthree","new_text":"new:\n  nested\nend"}]`, "head\n    new:\n      nested\n    end\ntail\n", "", "", 1},
		{"negative indent shift", "note.txt", "head\n  one:\n    two\n  three\ntail\n", `[{"old_text":"    one:\n      two\n    three","new_text":"    new:\n      nested\n    end"}]`, "head\n  new:\n    nested\n  end\ntail\n", "", "", 1},
		{"single whole line indent", "note.txt", "  one\n", `[{"old_text":"    one","new_text":"    new\n      nested"}]`, "  new\n    nested\n", "", "", 1},
		{"indent does not match partial lines", "note.txt", "  one two\n", `[{"old_text":"    one","new_text":"    new"}]`, "  one two\n", "edit_failed", "old_text not found", 0},
		{"exact wins over fallback", "note.txt", "one\nline\none \nline\n", `[{"old_text":"one\nline","new_text":"new","replace_all":true}]`, "new\none \nline\n", "", "", 1},
		{"exact ambiguity", "note.txt", "one and one\n", `[{"old_text":"one","new_text":"two"}]`, "one and one\n", "edit_failed", `edit 1 of 1: old_text matched 2 occurrences in "note.txt"; no changes were written. Include more surrounding lines in old_text for a unique match, or set replace_all=true.`, 0},
		{"exact overlap", "note.txt", "skip()\nskip()\nskip()\n", `[{"old_text":"skip()\nskip()","new_text":"keep()"}]`, "", "edit_failed", "matched 2 occurrences", 0},
		{"CRLF overlap", "note.txt", "skip()\r\nskip()\r\nskip()\r\n", `[{"old_text":"skip()\nskip()","new_text":"keep()"}]`, "", "edit_failed", "matched 2 occurrences", 0},
		{"trailing whitespace overlap", "note.txt", "skip() \nskip() \nskip() \n", `[{"old_text":"skip()\nskip()","new_text":"keep()"}]`, "", "edit_failed", "matched 2 occurrences", 0},
		{"indent overlap", "note.txt", "  skip()\n  skip()\n  skip()\n", `[{"old_text":"    skip()\n    skip()","new_text":"    keep()"}]`, "", "edit_failed", "matched 2 occurrences", 0},
		{"replace all skips overlaps", "note.txt", "skip()\nskip()\nskip()\n", `[{"old_text":"skip()\nskip()","new_text":"keep()","replace_all":true}]`, "keep()\nskip()\n", "", "", 1},
		{"CRLF ambiguity", "note.txt", "one\r\ntwo\r\none\r\ntwo\r\n", `[{"old_text":"one\ntwo","new_text":"new"}]`, "one\r\ntwo\r\none\r\ntwo\r\n", "edit_failed", "matched 2 occurrences", 0},
		{"trailing whitespace ambiguity", "note.txt", "one \ntwo\none\t\ntwo\n", `[{"old_text":"one\ntwo","new_text":"new"}]`, "one \ntwo\none\t\ntwo\n", "edit_failed", "matched 2 occurrences", 0},
		{"indent ambiguity", "note.txt", "  one\n    two\n\n    one\n      two\n", `[{"old_text":"one\n  two","new_text":"new"}]`, "  one\n    two\n\n    one\n      two\n", "edit_failed", "matched 2 occurrences", 0},
		{"replace all", "note.txt", "one and one\n", `[{"old_text":"one","new_text":"two","replace_all":true}]`, "two and two\n", "", "", 2},
		{"replace all with individual indent", "note.txt", "  one\n    two\n\n    one\n      two\n", `[{"old_text":"one\n  two","new_text":"new\n  nested","replace_all":true}]`, "  new\n    nested\n\n    new\n      nested\n", "", "", 2},
		{"remove", "note.txt", "one two\n", `[{"old_text":"two","new_text":""}]`, "one \n", "", "", 1},
		{"identical", "note.txt", "one\n", `[{"old_text":"one","new_text":"one"}]`, "one\n", "invalid_arguments", "edit 1 of 1: old_text and new_text are identical", 0},
		{"outside", "../note.txt", "one\n", `[{"old_text":"one","new_text":"two"}]`, "one\n", "invalid_arguments", `"../note.txt" escapes the workspace root`, 0},
		{"symlink", "link.txt", "one\n", `[{"old_text":"one","new_text":"two"}]`, "one\n", "edit_failed", `target "link.txt" is a symbolic link`, 0},
		{"directory", "dir", "one\n", `[{"old_text":"one","new_text":"two"}]`, "one\n", "edit_failed", `target "dir" is a directory`, 0},
		{"missing file", "missing.txt", "one\n", `[{"old_text":"one","new_text":"two"}]`, "one\n", "edit_failed", `target "missing.txt" does not exist; use write_file to create it`, 0},
		{"input too large", "note.txt", strings.Repeat("a", 16<<20+1), `[{"old_text":"a","new_text":""}]`, "", "edit_failed", "exceeds the 16 MiB file size limit", 0},
		{"output too large", "note.txt", strings.Repeat("a", 8<<20+1), `[{"old_text":"a","new_text":"bb","replace_all":true}]`, "", "edit_failed", "exceeds the 16 MiB file size limit", 0},
		{"shrink before writing", "note.txt", strings.Repeat("a", 8<<20+1), `[{"old_text":"a","new_text":"bb","replace_all":true},{"old_text":"bb","new_text":"-","replace_all":true}]`, strings.Repeat("-", 8<<20+1), "", "", 2 * (8<<20 + 1)},
	}
	// 2. 执行公开工具，检查结果、提交次数、磁盘内容和权限。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			note := filepath.Join(root, "note.txt")
			if err := os.WriteFile(note, []byte(tt.original), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("note.txt", filepath.Join(root, "link.txt")); err != nil {
				t.Fatal(err)
			}
			toolWorkspace := &countingEditWorkspace{Workspace: newTestWorkspace(t, root)}
			tool, err := tools.NewEditFileTool(tools.NewEditFileToolOpt(toolWorkspace))
			if err != nil {
				t.Fatal(err)
			}
			path := tt.path
			if tt.name == "exact" {
				path = note
			}
			arguments, err := json.Marshal(map[string]any{"path": path, "edits": json.RawMessage(tt.edits)})
			if err != nil {
				t.Fatal(err)
			}
			result := runTool(t, tool, &defs.ToolCall{
				CallID:    "edit",
				Name:      "edit_file",
				Arguments: string(arguments),
			})
			wantContent := tt.expected
			wantWrites := 1
			if tt.code != "" {
				if result.Error == nil || result.Error.Code != tt.code || !strings.Contains(result.Error.Message, tt.message) {
					t.Fatalf("error = %+v, want %s with %q", result.Error, tt.code, tt.message)
				}
				wantWrites = 0
				wantContent = tt.original
			} else {
				if result.Error != nil {
					t.Fatal(result.Error)
				}
				var output struct {
					Path         string `json:"path"`
					Replacements int    `json:"replacements"`
				}
				if err := json.Unmarshal(result.Content, &output); err != nil || output.Path != tt.path || output.Replacements != tt.replacements {
					t.Fatalf("result = %s, error = %v", result.Content, err)
				}
			}
			if toolWorkspace.writes != wantWrites {
				t.Fatalf("writes = %d, want %d", toolWorkspace.writes, wantWrites)
			}
			if content, err := os.ReadFile(note); err != nil || string(content) != wantContent {
				t.Fatalf("file content changed unexpectedly: got %d bytes, want %d bytes; error = %v", len(content), len(wantContent), err)
			}
			if info, err := os.Stat(note); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("file info = %v, error = %v, want mode 0600", info, err)
			}
		})
	}
}

// countingEditWorkspace 记录工具提交次数，每次提交写入真实文件。
type countingEditWorkspace struct {
	workspace.Workspace
	writes int
}

// WriteFile 记录一次提交并写入真实工作区。
func (w *countingEditWorkspace) WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode, createOnly bool) error {
	// 1. 统计写入次数并提交文件。
	w.writes++
	return w.Workspace.WriteFile(ctx, path, data, mode, createOnly)
}
