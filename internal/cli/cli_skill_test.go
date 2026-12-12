package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

func TestSkillCommandArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"skill", "list", "extra"}, "unknown command"},
		{[]string{"skill", "search"}, "accepts 1 arg"},
		{[]string{"skill", "get"}, "accepts between 1 and 2 arg"},
		{[]string{"skill", "get", "openvaala", "reference/cli.md", "extra"}, "accepts between 1 and 2 arg"},
		{[]string{"skill", "enable"}, "accepts 1 arg"},
		{[]string{"skill", "disable", "sample", "extra"}, "accepts 1 arg"},
	} {
		t.Run(strings.Join(tc.args[1:], " "), func(t *testing.T) {
			command := NewCLI(&CLIOpt{})
			command.SetArgs(tc.args)
			if err := command.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// TestSkillToggleCommands 检查本机连接和 --url 的切换、列表、搜索及正文读取。
func TestSkillToggleCommands(t *testing.T) {
	for _, tc := range []struct {
		name   string
		useURL bool
	}{
		{name: "local"},
		{
			name:   "explicit_url",
			useURL: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 启动有一个可切换 Skill 的实际 serve。
			t.Setenv("HOME", t.TempDir())
			t.Setenv("OPENVAALA_URL", "")
			t.Setenv("OPENVAALA_TOKEN", "")
			listen := getFreeServeAddress(t)
			serverConfig := newServeConfig(t, "http://127.0.0.1:1", listen, serveTestToken)
			writeTestFiles(t, map[string]string{
				filepath.Join(filepath.Dir(serverConfig), "skills", "toggle-demo", "SKILL.md"): "---\nname: toggle-demo\ndescription: Toggle test skill\n---\nToggle test body\n",
			})
			startTestServe(t, serverConfig, listen)
			clientConfig := serverConfig
			args := []string{"skill", "--agent", "assistant"}
			if tc.useURL {
				clientConfig = writeTestConfig(t, "http://127.0.0.1:1", "assistant")
				args = append(args, "--url", "ws://"+listen+"/api/v1/openvaala", "--token", serveTestToken)
			}

			// 2. 关闭后仍能列表查看，不能搜索或读取；打开后恢复使用。
			for _, command := range []struct {
				args     []string
				want     string
				unwanted string
				wantErr  string
			}{
				{args: []string{"disable", "toggle-demo"}},
				{
					args: []string{"list"},
					want: "toggle-demo [disabled] Toggle test skill",
				},
				{
					args:     []string{"search", "toggle-demo"},
					unwanted: "toggle-demo",
				},
				{
					args:    []string{"get", "toggle-demo"},
					wantErr: `skill "toggle-demo" is not available`,
				},
				{args: []string{"enable", "toggle-demo"}},
				{
					args:     []string{"list"},
					want:     "toggle-demo Toggle test skill",
					unwanted: "toggle-demo [disabled]",
				},
				{
					args: []string{"search", "toggle-demo"},
					want: "toggle-demo Toggle test skill",
				},
				{
					args: []string{"get", "toggle-demo"},
					want: "Toggle test body",
				},
			} {
				stdout, err := runCLI(t, clientConfig, append(args, command.args...)...)
				if command.wantErr != "" {
					if err == nil || !strings.Contains(err.Error(), command.wantErr) {
						t.Fatalf("skill %v error = %v, want %q", command.args, err, command.wantErr)
					}
					continue
				}
				if err != nil || !strings.Contains(stdout, command.want) || command.unwanted != "" && strings.Contains(stdout, command.unwanted) {
					t.Fatalf("skill %v = %q, %v; want %q, exclude %q", command.args, stdout, err, command.want, command.unwanted)
				}
			}
		})
	}
}

func TestSkillLookupHint(t *testing.T) {
	const hint = `run "openvaala skill list" to list available skills`
	for _, tc := range []struct {
		message  string
		wantHint bool
	}{
		{`skill "sample" is not available`, true},
		{"file is not a regular file", false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("OPENVAALA_URL", newCLICommandRPCServer(t, "skill/get", nil, &runtimeprotocol.JSONRPCError{Code: runtimeprotocol.ErrorCodeRuntime, Message: tc.message}))
			_, err := runCLI(t, "", "skill", "get", "sample")
			if err == nil || !strings.Contains(err.Error(), tc.message) || strings.Contains(err.Error(), hint) != tc.wantHint {
				t.Fatalf("error = %v, want %q with hint=%t", err, tc.message, tc.wantHint)
			}
		})
	}
}
