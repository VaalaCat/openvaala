package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

func TestExecCommandArguments(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"requires separator", []string{"exec", "--executor", "local", "pwd"}, "exec requires a command after --"},
		{"requires executor", []string{"exec", "--", "pwd"}, "required flag(s)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := NewCLI(&CLIOpt{})
			command.SetArgs(tc.args)
			if err := command.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestExecutorToolErrorHints(t *testing.T) {
	for _, tc := range []struct {
		name, arguments, content, want string
		failure                        *defs.ToolError
	}{
		{"invalid JSON", "{", "", `tool arguments must be valid JSON, e.g. openvaala executor tool read_file '{"path":"README.md"}'`, nil},
		{"no partial result", `{}`, `null`, "[tool_not_found] unavailable", &defs.ToolError{Code: "tool_not_found", Message: "unavailable"}},
		{"partial result", `{}`, `{"added":["first.txt"]}`, "[commit_failed] commit stopped\nPartial result: {\"added\":[\"first.txt\"]}", &defs.ToolError{Code: "commit_failed", Message: "commit stopped"}},
		{"no code", `{}`, "", "missing code", &defs.ToolError{Message: "missing code"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			if tc.failure != nil {
				t.Setenv("OPENVAALA_URL", newCLICommandRPCServer(t, "executor/tool", defs.ToolResult{Error: tc.failure, Content: json.RawMessage(tc.content)}, nil))
			}
			if out, err := runCLI(t, "", "executor", "tool", "read_file", tc.arguments); err == nil || err.Error() != tc.want || out != "" {
				t.Fatalf("error = %v, output = %q; want %q", err, out, tc.want)
			}
		})
	}
}

// TestCopyCommandArguments 检查复制命令实际发出的路径和输入错误。
func TestCopyCommandArguments(t *testing.T) {
	for _, tc := range []struct{ source, target, expectedError string }{
		{"local:dist/setup.exe", `vaadesk:C:\Users\me\Downloads\`, ""},
		{"dist/setup.exe", "vaadesk:Downloads/", "openvaala executor ls"},
		{"local:dist/setup.exe", "vaadesk:", "openvaala executor ls"},
	} {
		t.Run(tc.source+"/"+tc.target, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			if tc.expectedError == "" {
				url := newCLICommandRPCServer(t, "executor/copyFile", workspace.FileCopyResult{TargetPath: `C:\Users\me\Downloads\setup.exe`, Bytes: 9, Overwritten: true}, nil, func(params json.RawMessage) {
					var got runtime.ExecutorCopyFileRequest
					want := runtime.ExecutorCopyFileRequest{SourceExecutor: "local", SourcePath: "dist/setup.exe", TargetExecutor: "vaadesk", TargetPath: `C:\Users\me\Downloads\`, Cwd: "cwd", Overwrite: true}
					if err := json.Unmarshal(params, &got); err != nil || got != want {
						t.Errorf("request = %+v, %v, want %+v", got, err, want)
					}
				})
				t.Setenv("OPENVAALA_URL", url)
			}
			out, err := runCLI(t, "", "cp", tc.source, tc.target, "--cwd", "cwd", "--overwrite")
			if tc.expectedError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.expectedError) {
					t.Fatalf("error = %v, want %q", err, tc.expectedError)
				}
			} else if err != nil || !strings.Contains(out, "9 bytes, overwritten") {
				t.Fatalf("output = %q, %v", out, err)
			}
		})
	}
}
