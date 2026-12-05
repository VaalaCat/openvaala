package tools_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor/tools"
)

// TestWriteFile 验证整个文件的新建、覆写和拒绝条件。
func TestWriteFile(t *testing.T) {
	// 1. 列出成功写入和失败用例。
	tests := []struct {
		name, path, content, code, message string
		absolute, created                  bool
		mode                               fs.FileMode
	}{
		{"create nested", "a/b/note.txt", "汉字\n", "", "", false, true, 0o644},
		{"overwrite absolute", "note.txt", "new", "", "", true, false, 0o600},
		{"create empty", "empty.txt", "", "", "", false, true, 0o644},
		{"outside relative", "../escape.txt", "new", "invalid_arguments", `"../escape.txt" escapes the workspace root`, false, false, 0},
		{"outside absolute", "../escape.txt", "new", "invalid_arguments", "escapes the workspace root", true, false, 0},
		{"workspace root", ".", "new", "invalid_arguments", "points to the workspace root", true, false, 0},
		{"invalid path", "bad\x00file", "new", "invalid_arguments", `"bad\x00file" must not be empty or contain NUL`, false, false, 0},
		{"directory", "dir", "new", "write_failed", `target "dir" is a directory`, false, false, 0},
		{"symlink", "link.txt", "new", "write_failed", `target "link.txt" is a symbolic link`, false, false, 0},
		{"too large", "note.txt", strings.Repeat("界", (16<<20)/3+1), "invalid_arguments", "exceeds the 16 MiB file size limit", false, false, 0},
	}
	// 2. 在独立工作区执行，检查结果和实际文件权限。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			note := filepath.Join(root, "note.txt")
			if err := os.WriteFile(note, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("note.txt", filepath.Join(root, "link.txt")); err != nil {
				t.Fatal(err)
			}
			tool, err := tools.NewWriteFileTool(tools.NewWriteFileToolOpt(newTestWorkspace(t, root)))
			if err != nil {
				t.Fatal(err)
			}
			path := tt.path
			if tt.absolute {
				path = filepath.Join(root, path)
			}
			arguments, err := json.Marshal(map[string]string{"path": path, "content": tt.content})
			if err != nil {
				t.Fatal(err)
			}
			result := runTool(t, tool, &defs.ToolCall{
				CallID:    "write",
				Name:      "write_file",
				Arguments: string(arguments),
			})
			if tt.code != "" {
				if result.Error == nil || result.Error.Code != tt.code || !strings.Contains(result.Error.Message, tt.message) {
					t.Fatalf("error = %+v, want %s with %q", result.Error, tt.code, tt.message)
				}
				if content, err := os.ReadFile(note); err != nil || string(content) != "original" {
					t.Fatalf("original changed: %q, %v", content, err)
				}
				return
			}
			if result.Error != nil {
				t.Fatal(result.Error)
			}
			var output struct {
				Path    string `json:"path"`
				Created bool   `json:"created"`
				Bytes   int    `json:"bytes"`
			}
			if err := json.Unmarshal(result.Content, &output); err != nil || output.Path != tt.path || output.Created != tt.created || output.Bytes != len(tt.content) {
				t.Fatalf("result = %s, error = %v", result.Content, err)
			}
			fullPath := filepath.Join(root, tt.path)
			if content, err := os.ReadFile(fullPath); err != nil || string(content) != tt.content {
				t.Fatalf("content = %q, error = %v, want %q", content, err, tt.content)
			}
			if info, err := os.Stat(fullPath); err != nil || info.Mode().Perm() != tt.mode {
				t.Fatalf("file info = %v, error = %v, want mode %o", info, err, tt.mode)
			}
		})
	}
}
