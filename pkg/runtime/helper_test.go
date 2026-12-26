package runtime

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

func TestWorkspacePathRules(t *testing.T) {
	localRoot := t.TempDir()
	local, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(localRoot))
	if err != nil {
		t.Fatal(err)
	}
	remote, err := workspace.NewSSHWorkspace(workspace.NewSSHWorkspaceOpt("/srv/project", "me@devbox", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	for _, tc := range []struct {
		name                       string
		work                       workspace.Workspace
		path, resolved             string
		absolute, relative, within bool
	}{
		{"local absolute", local, localRoot, localRoot, true, false, true},
		{"local relative", local, filepath.Join("dir", "file"), filepath.Join(localRoot, "dir", "file"), false, true, true},
		{"local outside", local, filepath.Join("..", "file"), filepath.Join(localRoot, "..", "file"), false, false, false},
		{"ssh absolute", remote, "/srv/project/./file", "/srv/project/file", true, false, true},
		{"ssh relative", remote, "dir/../file", "/srv/project/file", false, true, true},
		{"ssh prefix lookalike", remote, "/srv/project-other/file", "/srv/project-other/file", true, false, false},
		{"ssh backslash in name", remote, `C:\file`, `/srv/project/C:\file`, false, true, true},
		{"ssh outside", remote, "../file", "/srv/file", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolved := workspace.GetWorkspaceAbsolutePath(tc.work, tc.work.GetRootDirectory(), tc.path)
			if resolved != tc.resolved || workspace.IsAbsolutePath(tc.work.GetPathStyle(), tc.path) != tc.absolute ||
				isRelativeWorkspacePath(tc.work, tc.path) != tc.relative || workspace.IsWorkspacePathWithin(tc.work, tc.work.GetRootDirectory(), resolved) != tc.within {
				t.Fatalf("path %q resolved as %q, want %q and abs=%v rel=%v within=%v", tc.path, resolved, tc.resolved, tc.absolute, tc.relative, tc.within)
			}
		})
	}
}

// TestCountConversationMessages 检查各类 Item 是否计入对话消息数。
func TestCountConversationMessages(t *testing.T) {
	// 1. 准备用户消息、Agent 回复和不计数的 Item。
	message := func(from *defs.Address, modelCallID defs.ModelCallID) *defs.Item {
		return &defs.Item{
			ID:          defs.NewItemID(),
			ModelCallID: modelCallID,
			Kind:        defs.ItemMessage,
			Message:     &defs.Message{From: from},
		}
	}
	tests := []struct {
		name string
		item *defs.Item
		want int
	}{
		{
			name: "user_message",
			item: message(&defs.Address{Kind: defs.IdentityUser}, ""),
			want: 1,
		},
		{
			name: "root_agent_reply",
			item: message(&defs.Address{
				Kind: defs.IdentityAgent,
				ID:   "root",
			}, defs.NewModelCallID()),
			want: 1,
		},
		// 分叉回复保留来源根 Session 的发送地址，ModelCallID 标记它是模型回复。
		{
			name: "copied_agent_reply",
			item: message(&defs.Address{
				Kind: defs.IdentityAgent,
				ID:   "source-root",
			}, defs.NewModelCallID()),
			want: 1,
		},
		{
			name: "child_agent_result",
			item: message(&defs.Address{
				Kind: defs.IdentityAgent,
				ID:   "child",
			}, ""),
			want: 0,
		},
		{
			name: "message_without_sender",
			item: message(nil, defs.NewModelCallID()),
			want: 0,
		},
		{
			name: "reasoning",
			item: &defs.Item{
				ID:          defs.NewItemID(),
				ModelCallID: defs.NewModelCallID(),
				Kind:        defs.ItemReasoning,
				Reasoning:   &defs.Reasoning{},
			},
			want: 0,
		},
		{
			name: "message_kind_without_payload",
			item: &defs.Item{
				ID:   defs.NewItemID(),
				Kind: defs.ItemMessage,
			},
			want: 0,
		},
		{
			name: "tool_result",
			item: &defs.Item{
				ID:         defs.NewItemID(),
				Kind:       defs.ItemToolResult,
				ToolResult: &defs.ToolResult{},
			},
			want: 0,
		},
		{
			name: "context_summary",
			item: &defs.Item{
				ID:             defs.NewItemID(),
				ModelCallID:    defs.NewModelCallID(),
				Kind:           defs.ItemContextSummary,
				ContextSummary: &defs.ContextSummary{},
			},
			want: 0,
		},
		{
			name: "model_error",
			item: &defs.Item{
				ID:         defs.NewItemID(),
				Kind:       defs.ItemModelError,
				ModelError: &defs.ModelError{},
			},
			want: 0,
		},
		{
			name: "tool_call",
			item: &defs.Item{
				ID:          defs.NewItemID(),
				ModelCallID: defs.NewModelCallID(),
				Kind:        defs.ItemToolCall,
				ToolCall:    &defs.ToolCall{},
			},
			want: 0,
		},
	}
	// 2. 逐项核对计数。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := countConversationMessages([]dao.LoggedItem{{
				Ordinal: 1,
				Item:    tt.item,
			}}); got != tt.want {
				t.Fatalf("countConversationMessages() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestExecutorDetailsCapabilities(t *testing.T) {
	vnc := &defs.DesktopConfig{VNCAddress: "offline:5900", VNCPassword: "private"}
	for _, tc := range []struct {
		name     string
		executor executor.Executor
		want     []defs.ExecutorCapability
	}{
		{"手机本机", executor.NewLocalExecutor(&defs.ExecutorDefinition{DisableLocalExec: true}), []defs.ExecutorCapability{defs.ExecutorCapabilityFile}},
		{"手机 VNC", executor.NewLocalExecutor(&defs.ExecutorDefinition{DisableLocalExec: true, Desktop: vnc}), []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityDesktop}},
		{"virtual", executor.NewVirtualExecutor(executor.NewVirtualExecutorOpt(&defs.ExecutorDefinition{}, nil)), []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand}},
		{"virtual VNC", executor.NewVirtualExecutor(executor.NewVirtualExecutorOpt(&defs.ExecutorDefinition{Desktop: vnc}, nil)), []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand, defs.ExecutorCapabilityDesktop}},
		{"memory VNC", executor.NewMemoryExecutor(executor.NewMemoryExecutorOpt(&defs.ExecutorDefinition{Desktop: vnc}, "")), []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityDesktop}},
		{"SSH", executor.NewSSHExecutor(executor.NewSSHExecutorOpt(&defs.ExecutorDefinition{}, "test@offline", "")), []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand, defs.ExecutorCapabilityTerminal, defs.ExecutorCapabilityBrowser, defs.ExecutorCapabilityDesktop}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := newExecutorDetails([]executor.Executor{tc.executor})
			if !slices.Equal(got[0].Capabilities, tc.want) {
				t.Fatalf("capabilities = %v, want %v", got[0].Capabilities, tc.want)
			}
		})
	}
}
