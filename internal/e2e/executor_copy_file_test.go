//go:build linux || darwin

package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/stretchr/testify/require"
)

// TestExecutorCopyFile 用真实 CLI 和原生 Agent 复制二进制文件到仅有文件权限的 envd。
func TestExecutorCopyFile(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
	defer cancel()
	fixture := newConversationManagementFixture(t, buildOpenVaala(t))
	fixture.writeConfigFiles(t, map[string]string{
		"agents/readonly.yaml": "name: readonly\ninstructions: Read only.\nmodel: {provider: local, model: default}\ntools: [read_file]\n",
		"agents/no-copy.yaml":  "name: no-copy\ninstructions: Do not copy files.\nmodel: {provider: local, model: default}\ntools: [bash]\n",
	})
	fixture.reloadConfig(t)
	remoteRoot := t.TempDir()
	const remoteID = "file-copy-target"
	startCopyTestEnvd(t, fixture, fixture.binary, remoteID, remoteRoot, []defs.ExecutorCapability{defs.ExecutorCapabilityFile})
	source := filepath.Join(t.TempDir(), "source.bin")
	content := []byte{0, 0x12, 0xff, 0x80}
	require.NoError(t, os.WriteFile(source, content, 0600))
	cli := exec.CommandContext(ctx, fixture.binary, "--config-file", fixture.config, "cp", "local:"+source, remoteID+":cli/")
	cli.Env = getE2EEnvironment(filepath.Dir(fixture.config))
	stdout, err := cli.Output()
	require.NoError(t, err)
	require.Contains(t, string(stdout), "4 bytes")
	requireCopyTestFile(t, filepath.Join(remoteRoot, "cli", "source.bin"), content)

	for _, tc := range []struct{ agent, target, wantError string }{
		{"assistant", "tool/result.bin", ""},
		{"assistant", "../escape.bin", "outside"},
		{"readonly", "readonly.bin", "is not available"},
		{"no-copy", "disabled.bin", "is not available"},
	} {
		t.Run(tc.agent+"/"+tc.target, func(t *testing.T) {
			record, err := fixture.control.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: tc.agent,
				ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: remoteID, ExecutorIDs: []string{defs.LocalExecutorID, remoteID}},
			})
			require.NoError(t, err)
			observer := openRuntimeObserver(t, fixture.config, record.ID)
			observer.startTurn(t, "Copy my binary file.")
			args, err := json.Marshal(map[string]string{"executor": remoteID, "source_executor": "local", "source_path": source, "target_path": tc.target})
			require.NoError(t, err)
			fixture.model.next(t).reply <- e2eModelReply{tool: "copy_file", arguments: string(args)}
			result := fixture.model.next(t)
			toolResult := getModelToolResult(t, result.body)
			if tc.wantError == "" {
				require.Nil(t, toolResult.Error)
				require.Contains(t, string(toolResult.Content), `"bytes":4`)
				requireCopyTestFile(t, filepath.Join(remoteRoot, tc.target), content)
			} else {
				require.NotNil(t, toolResult.Error)
				require.Contains(t, toolResult.Error.Message, tc.wantError)
				_, err := os.Stat(filepath.Join(remoteRoot, tc.target))
				require.ErrorIs(t, err, os.ErrNotExist)
			}
			result.reply <- e2eModelReply{text: "done"}
			readTurnFinished(t, observer, defs.TurnStatusCompleted)
		})
	}
}

func startCopyTestEnvd(t *testing.T, fixture *conversationManagementFixture, binary, id, root string, capabilities []defs.ExecutorCapability) {
	t.Helper()
	_, err := fixture.control.SetExecutor(t.Context(), defs.ExecutorConfig{ID: id, Description: id, Kind: defs.ExecutorKindEnvd, WorkspaceDirectory: root, Capabilities: capabilities})
	require.NoError(t, err)
	server, err := getE2EServerConnection(getE2EServerConnectionPath(fixture.config))
	require.NoError(t, err)
	commands, err := fixture.control.GetExecutorConnectCommands(t.Context(), id, server.URL)
	require.NoError(t, err)
	machine, cancel := context.WithCancel(t.Context())
	process := exec.CommandContext(machine, binary, "envd", "connect", commands.Link, "--envd-config", filepath.Join(t.TempDir(), "envd.yaml"))
	t.Cleanup(cancel)
	require.NoError(t, process.Start())
	t.Cleanup(func() { cancel(); _ = process.Wait() })
	waitEnvdStatus(t, t.Context(), fixture.control, id, defs.EnvdOnline)
}

func requireCopyTestFile(t *testing.T, path string, content []byte) {
	t.Helper()
	actual, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, content, actual)
}
