package app

import (
	"context"
	"errors"
	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// TestImportSessionPreview 绘制展开的原生导入项，并检查正文没有越出标题行的范围。
func TestImportSessionPreview(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tt.name, func(t *testing.T) {
			const title = "检查发布清单"
			const preview = "请核对本次发布涉及的改动。"
			const cwd = "/work/projects/release"
			d := testDesktop()
			d.importDialog = &sessionImportDialog{
				location: runtime.ExternalAgentLocation{AgentName: "Traex", ExecutorID: "local", Cwd: cwd},
				selected: "release",
				sessions: []externalagent.ExternalSessionInfo{
					{SessionID: "release", Title: title, Cwd: cwd, UpdatedAt: 1796748720000},
					{SessionID: "checks", Title: "复核验收结果", Cwd: cwd, UpdatedAt: 1796745000000},
				},
				preview: externalagent.ExternalSessionPreview{FirstUserMessage: preview, LastUserMessage: "把需要补充验证的地方列出来。"},
			}
			theme, _ := kit.BuildTheme("workbench", "one", tt.dark)
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(theme.Colors.Panel)).Children(func() { d.importSessionView() })
			}, 800, 480)
			header, foundTitle := tester.Find(title)
			body, foundPreview := tester.Find(preview)
			if !foundTitle || !foundPreview || body.X < header.X || body.Y <= header.Y {
				t.Fatalf("标题和预览未垂直对齐：标题=%+v 预览=%+v", header, body)
			}
			if dir := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE"); dir != "" {
				path := filepath.Join(dir, "openvaala-import-"+tt.name+".png")
				file, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				if err := png.Encode(file, tester.Image()); err != nil {
					t.Fatal(err)
				}
			}
			d.importDialog.preview.LastUserMessage = preview
			tester.Frame()
			count := 0
			for _, text := range tester.Texts() {
				if text == preview {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("相同的首末预览显示了 %d 次", count)
			}
		})
	}
}

type importDirectoryClient struct {
	runtimeclient.Client
	err error
}

func (c *importDirectoryClient) ResolveWorkspaceDirectory(context.Context, *runtimeclient.ResolveWorkspaceDirectoryRequest) (string, error) {
	return "", c.err
}

// TestImportDirectoryFailureOnlyShowsToast 验证导入准备失败不更新工作目录表单。
func TestImportDirectoryFailureOnlyShowsToast(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"invalid directory", errors.New("directory not found")}, {"connection lost", runtimeclient.ErrConnectionLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.ctx, d.newDirectory = t.Context(), "/work/missing"
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window, d.client = win, &importDirectoryClient{err: tc.err}
			d.openSessionImport(&runtime.AgentInfo{Name: "external"})
			d.tasks.Wait()
			win.dispatch()
			if d.importDialog != nil || len(d.pendingToasts) != 1 || d.pendingToasts[0].Description != tc.err.Error() {
				t.Fatalf("unexpected import feedback: toast=%+v", d.pendingToasts)
			}
		})
	}
}
