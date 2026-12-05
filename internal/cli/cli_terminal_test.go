package cli

import (
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

func TestTerminalCommandArguments(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"close", "accepts 1 arg"},
		{"send", "accepts 2 arg"},
		{"capture", "accepts 1 arg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := NewCLI(&CLIOpt{})
			command.SetArgs([]string{"terminal", tc.name})
			if err := command.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestTerminalLookupHints(t *testing.T) {
	const hint = `run "openvaala terminal ls" to list active terminals in this conversation`
	for _, tc := range []struct {
		args            []string
		method, message string
		code            int
		wantHint        bool
	}{
		{[]string{"close", "unknown"}, "terminal/close", "permission denied", runtimeprotocol.ErrorCodeRuntime, true},
		{[]string{"send", "unknown", "hello"}, "terminal/input", "terminal not found", runtimeprotocol.ErrorCodeTerminalNotFound, true},
		{[]string{"capture", "unknown"}, "terminal/capture", "terminal not found", runtimeprotocol.ErrorCodeTerminalNotFound, true},
		{[]string{"capture", "known", "--lines=-1"}, "terminal/capture", "lines must be non-negative", runtimeprotocol.ErrorCodeRuntime, false},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("OPENVAALA_URL", newCLICommandRPCServer(t, tc.method, nil, &runtimeprotocol.JSONRPCError{Code: tc.code, Message: tc.message}))
			_, err := runCLI(t, "", append([]string{"terminal"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.message) || strings.Contains(err.Error(), hint) != tc.wantHint {
				t.Fatalf("error = %v, want %q with hint=%t", err, tc.message, tc.wantHint)
			}
		})
	}
}
