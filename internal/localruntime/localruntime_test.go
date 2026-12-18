package localruntime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

func TestLocalRuntime(t *testing.T) {
	for _, tc := range []struct {
		name           string
		invalidDataDir bool
	}{{name: "mobile"}, {name: "file_as_data_directory", invalidDataDir: true}} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 配置不发起网络请求的模型，启动沙箱内的 Runtime。
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			opt := LocalRuntimeOpt{ConfigDir: t.TempDir(), DataDir: filepath.Join(t.TempDir(), "data"), DisableLocalExec: true}
			if err := os.Mkdir(filepath.Join(opt.ConfigDir, "models"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(opt.ConfigDir, "models", "local.yaml"), []byte("id: local\nprotocol: openai_chat\nbase_url: http://127.0.0.1:1\nmodels:\n  default: {}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.invalidDataDir {
				if err := os.WriteFile(opt.DataDir, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			local, err := StartLocalRuntime(ctx, opt)
			if tc.invalidDataDir {
				if err == nil || !strings.Contains(err.Error(), "data directory") || local != nil {
					t.Fatalf("StartLocalRuntime = %v, %v", local, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := local.Close(context.Background()); err != nil {
					t.Error(err)
				}
			})
			// 2. 通过真实连接创建内存对话，检查默认执行器和本机终端限制。
			url, token := local.GetEndpoint()
			if token == "" || !strings.HasPrefix(url, "ws://127.0.0.1:") {
				t.Fatal(url)
			}
			if healthy, err := local.EnsureListener(ctx); err != nil || healthy != url {
				t.Fatalf("healthy listener = %s, %v", healthy, err)
			}
			client := connectClient(t, ctx, url, token)
			record, err := client.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "default", Ephemeral: true})
			if err != nil {
				t.Fatal(err)
			}
			executors, err := client.ListConversationExecutors(ctx, &runtimeprotocol.ListExecutorsParams{ConversationID: record.ID})
			if err != nil || executors.DefaultExecutorID != "virtual" {
				t.Fatalf("executors = %+v, %v", executors, err)
			}
			if _, err := client.ReloadConfig(ctx); err != nil {
				t.Fatal(err)
			}
			location := defs.FileLocation{ConversationID: record.ID, SessionID: record.RootSessionID, Path: "test.txt"}
			if _, err := client.WriteFile(ctx, &runtime.WriteFileParams{Location: location, Content: "virtual contents", BaseRevision: runtime.MissingFileRevision}); err != nil {
				t.Fatal(err)
			}
			if _, err := client.OpenTerminal(ctx, &runtimeclient.TerminalOpenRequest{ExecutorID: "local", Rows: 24, Cols: 80}); err == nil || !strings.Contains(err.Error(), "local process execution is disabled") {
				t.Fatalf("local terminal = %v", err)
			}
			// 3. 关闭监听并重新连接，内存对话仍由同一 Runtime 提供。
			if err := local.listener.Close(); err != nil {
				t.Fatal(err)
			}
			next, err := local.EnsureListener(ctx)
			if err != nil || next == url {
				t.Fatalf("replacement listener = %s, %v", next, err)
			}
			reconnected := connectClient(t, ctx, next, token)
			file, err := reconnected.ReadFile(ctx, &runtime.ReadFileParams{Location: location})
			if err != nil || file.Content != "virtual contents" || file.ExecutorID != "virtual" {
				t.Fatalf("virtual file = %+v, %v", file, err)
			}
			got, err := reconnected.GetConversation(ctx, record.ID)
			if err != nil || got.ID != record.ID {
				t.Fatalf("GetConversation = %+v, %v", got, err)
			}
		})
	}
}

func connectClient(t *testing.T, ctx context.Context, url, token string) runtimeclient.Client {
	t.Helper()
	// 1. 运行客户端并在测试结束时等待事件通道关闭。
	client, err := runtimeclient.NewClient(runtimeclient.NewClientOpt(url, token))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = client.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		for range client.Events() {
		}
		<-done
	})
	return client
}
