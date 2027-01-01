package workspace_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/mark3labs/go-bash/command"
	"github.com/stretchr/testify/require"
)

func TestVirtualWorkspaceCommands(t *testing.T) {
	baseWorkspace, err := workspace.NewVirtualWorkspace(workspace.NewVirtualWorkspaceOpt("", map[string]*workspace.VirtualFile{
		"/skills/openvaala/SKILL.md": {Content: []byte("builtin skill")},
	}))
	require.NoError(t, err)
	defer baseWorkspace.Close()
	commandWorkspace, err := workspace.NewVirtualCommandWorkspace(baseWorkspace, command.Define("custom-command", func(_ context.Context, _ []string, c *command.Context) command.Result {
		fmt.Fprintln(c.Stdout, "custom output")
		return command.Result{}
	}))
	require.NoError(t, err)
	defer commandWorkspace.Close()

	for _, tt := range []struct {
		name      string
		workspace workspace.Workspace
		command   string
		stdout    string
		stderr    string
		exitCode  int
	}{
		{"write", baseWorkspace, "export TEST_VALUE=first; printf %s \"$TEST_VALUE\" > shared.txt", "", "", 0},
		{"next command", baseWorkspace, "cat shared.txt; printf %s \"${TEST_VALUE:-unset}\"", "firstunset", "", 0},
		{"custom command", commandWorkspace, "custom-command > custom.txt; cat shared.txt", "first", "", 0},
		{"shared file", baseWorkspace, "cat custom.txt", "custom output\n", "", 0},
		{"isolated command", baseWorkspace, "custom-command", "", "command not found", 127},
		{"preset file", baseWorkspace, "cat /skills/openvaala/SKILL.md", "builtin skill", "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			process, err := tt.workspace.StartProcess(t.Context(), &workspace.ProcessRequest{
				Directory: tt.workspace.GetRootDirectory(),
				Command:   tt.command,
				Stdout:    &stdout,
				Stderr:    &stderr,
			})
			require.NoError(t, err)
			code, err := waitProcess(t, process)
			require.NoError(t, err)
			require.Equal(t, tt.exitCode, code)
			require.Equal(t, tt.stdout, stdout.String())
			if tt.stderr == "" {
				require.Empty(t, stderr.String())
			} else {
				require.Contains(t, stderr.String(), tt.stderr)
			}
		})
	}

	t.Run("concurrent commands", func(t *testing.T) {
		started := time.Now()
		var processes []workspace.Process
		for range 2 {
			process, err := baseWorkspace.StartProcess(t.Context(), &workspace.ProcessRequest{
				Directory: baseWorkspace.GetRootDirectory(),
				Command:   "sleep 0.2",
			})
			require.NoError(t, err)
			processes = append(processes, process)
		}
		for _, process := range processes {
			code, err := waitProcess(t, process)
			require.NoError(t, err)
			require.Zero(t, code)
		}
		require.Less(t, time.Since(started), 350*time.Millisecond)
	})
}
