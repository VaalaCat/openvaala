//go:build !windows

package workspace_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// TestGlobalAgentsInstructionsExecutors 检查全局规则从对应工作区读取，SSH 使用远端主目录，virtual 跳过用户规则。
func TestGlobalAgentsInstructionsExecutors(t *testing.T) {
	// 1. 本机和 SSH 使用不同的主目录，虚拟工作区只准备项目规则。
	for _, kind := range workspaceKinds {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			f := newWorkspaceFixture(t, kind)
			if kind == "ssh" {
				// 测试 SFTP 服务的初始目录由测试进程的工作目录指定。
				home = t.TempDir()
				t.Chdir(home)
			}
			globalPath := filepath.Join(home, ".agents", "AGENTS.md")
			if err := os.MkdirAll(filepath.Dir(globalPath), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(globalPath, []byte("global "+kind), 0600); err != nil {
				t.Fatal(err)
			}
			projectPath := filepath.Join(f.root, "AGENTS.md")
			if err := f.workspace.WriteFile(t.Context(), projectPath, []byte("project "+kind), 0600, true); err != nil {
				t.Fatal(err)
			}
			// 2. 读取全部规则，验证文件来自对应环境、全局规则在前且作用域正确。
			got, err := workspace.GetWorkspaceAgentsInstructions(t.Context(), f.workspace)
			if err != nil {
				t.Fatal(err)
			}
			var want []workspace.AgentsInstructionFile
			if kind != "virtual" {
				want = append(want, workspace.AgentsInstructionFile{Path: globalPath, Text: "global " + kind, IsGlobal: true})
			}
			want = append(want, workspace.AgentsInstructionFile{Path: projectPath, Text: "project " + kind})
			if !slices.Equal(got, want) {
				t.Fatalf("instructions = %+v, want %+v", got, want)
			}
		})
	}
}
