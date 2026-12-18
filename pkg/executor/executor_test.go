package executor

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

func TestExecutors(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"config_provider_returns_list_in_order", func(t *testing.T) {
			first := NewLocalExecutor(&defs.ExecutorDefinition{ID: "a"})
			second := NewLocalExecutor(&defs.ExecutorDefinition{ID: "b"})
			provider := NewConfigExecutorProvider([]Executor{first, second})
			for _, id := range []defs.ConversationID{"", "conv-1"} {
				executors, err := provider.GetExecutors(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(executors, []Executor{first, second}) {
					t.Fatalf("executors = %v, want [first second]", executors)
				}
			}
		}},
		{"local_opens_workspace_at_root_directory", func(t *testing.T) {
			root := t.TempDir()
			executor := NewLocalExecutor(&defs.ExecutorDefinition{ID: "local", Kind: defs.ExecutorKindLocal})
			opened, err := executor.NewWorkspace(ctx, &NewWorkspaceRequest{RootDirectory: root})
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
			if err := opened.WriteFile(ctx, filepath.Join(root, "a.txt"), []byte("hi"), 0o644, false); err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(filepath.Join(root, "a.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if got := string(content); got != "hi" {
				t.Fatalf("got %q, want %q", got, "hi")
			}
		}},
		{"virtual_opens_a_new_workspace_each_time", func(t *testing.T) {
			definition := &defs.ExecutorDefinition{ID: "virtual", Kind: defs.ExecutorKindVirtual, WorkspaceDirectory: "/workspace"}
			executor := NewVirtualExecutor(NewVirtualExecutorOpt(definition, map[string][]byte{"/workspace/seed.txt": []byte("seed")}))
			first, err := executor.NewWorkspace(ctx, &NewWorkspaceRequest{})
			if err != nil {
				t.Fatal(err)
			}
			defer first.Close()
			file, err := first.ReadFile(ctx, "/workspace/seed.txt", 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(file.Content); got != "seed" {
				t.Fatalf("got %q, want %q", got, "seed")
			}
			if err := first.WriteFile(ctx, "/workspace/new.txt", []byte("x"), 0o644, false); err != nil {
				t.Fatal(err)
			}
			second, err := executor.NewWorkspace(ctx, &NewWorkspaceRequest{})
			if err != nil {
				t.Fatal(err)
			}
			defer second.Close()
			_, err = second.ReadFile(ctx, "/workspace/new.txt", 0, 100)
			if err == nil {
				t.Fatal("error = nil, want an error")
			}
		}},
		{"memory_maps_user_and_project", func(t *testing.T) {
			memoryDirectory := t.TempDir()
			executor := NewMemoryExecutor(NewMemoryExecutorOpt(&defs.ExecutorDefinition{ID: defs.MemoryExecutorID, Kind: defs.ExecutorKindMemory}, memoryDirectory))
			opened, err := executor.NewWorkspace(ctx, &NewWorkspaceRequest{MemoryProjectName: "projects/local/-tmp"})
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
			memoryWorkspace, ok := opened.(workspace.MemoryWorkspace)
			if !ok {
				t.Fatalf("workspace %T is not a MemoryWorkspace", opened)
			}
			if got := memoryWorkspace.GetProjectName(); got != "projects/local/-tmp" {
				t.Fatalf("got %q, want %q", got, "projects/local/-tmp")
			}
			if err := os.MkdirAll(filepath.Join(memoryDirectory, "user"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := opened.WriteFile(ctx, "user/MEMORY.md", []byte("m"), 0o644, false); err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(filepath.Join(memoryDirectory, "user", "MEMORY.md"))
			if err != nil {
				t.Fatal(err)
			}
			if got := string(content); got != "m" {
				t.Fatalf("got %q, want %q", got, "m")
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, test.run)
	}
}

// TestLocalBrowserSession 检查本机工作区继承或替换命令环境后的进程输出。
func TestLocalBrowserSession(t *testing.T) {
	// 1. 分别传入客户端环境、继承进程环境和保留已有会话。
	t.Setenv("OV_TEST_SOURCE", "parent")
	t.Setenv("AGENT_BROWSER_SESSION", "parent-session")
	client := []string{"AGENT_BROWSER_SESSION=old", "OV_TEST_SOURCE=client"}
	for _, tt := range []struct {
		// name 是环境来源。
		name string
		// env 是客户端变量。
		env []string
		// session 是请求指定的名称。
		session string
		// want 是 Bash 应打印的环境。
		want string
	}{{"client", client, "ov-ba897bf884f6", "client:ov-ba897bf884f6"}, {"inherit", nil, "ov-ba897bf884f6", "parent:ov-ba897bf884f6"}, {"no_conversation", client, "", "client:old"}, {"empty", []string{}, "ov-ba897bf884f6", ":ov-ba897bf884f6"}} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 保存原始变量，创建工作区并执行 Bash。
			original := slices.Clone(tt.env)
			root := t.TempDir()
			ws, err := NewLocalExecutor(&defs.ExecutorDefinition{ID: defs.LocalExecutorID}).NewWorkspace(t.Context(), &NewWorkspaceRequest{RootDirectory: root, Environment: tt.env, BrowserSessionName: tt.session})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.Close()
			var out bytes.Buffer
			process, err := ws.StartProcess(t.Context(), &workspace.ProcessRequest{Directory: root, Command: `printf '%s:%s' "$OV_TEST_SOURCE" "$AGENT_BROWSER_SESSION"`, Stdout: &out})
			if err != nil {
				t.Fatal(err)
			}
			// 2. 核对退出状态、进程输出和调用方的环境切片。
			if code, err := process.Wait(); err != nil || code != 0 || out.String() != tt.want {
				t.Fatalf("exit=%d err=%v output=%q want=%q", code, err, out.String(), tt.want)
			}
			if !slices.Equal(original, tt.env) {
				t.Fatalf("client environment changed: %v", tt.env)
			}
		})
	}
}
