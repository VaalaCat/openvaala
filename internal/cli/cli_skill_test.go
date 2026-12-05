package cli

import (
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
