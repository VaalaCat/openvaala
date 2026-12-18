package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/VaalaCat/llmkit"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

func TestGetAgentIconKey(t *testing.T) {
	for _, tt := range []struct{ name, command, want string }{
		{"agy", "", "antigravity"},
		{"Claude-Code-ACP", "", "claudecode"},
		{"custom", "/opt/bin/Gemini-CLI.exe", "geminicli"},
		{"amp-acp", "", "amp"},
		{"example-sampler", "/opt/bin/agent", ""},
		{"custom", "/opt/cursor/bin/agent", ""},
		{"custom", `C:\bin\codex-acp.exe`, "codex"},
		{"GitHub Copilot", "", "githubcopilot"},
		{"amp", "/bin/codex-acp", "amp"},
	} {
		t.Run(tt.name+tt.command, func(t *testing.T) {
			definition := AgentDefinition{Name: tt.name, Type: "external"}
			if tt.command != "" {
				definition.Type = defs.AgentTypeACP
				definition.ACP = &defs.ACPCommand{Command: tt.command}
			}
			if got := definition.GetIconKey(); got != tt.want {
				t.Fatalf("icon = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsEncryptedReasoningRejected(t *testing.T) {
	upstream := func(status int, code, message string) error {
		return &llmkit.Error{Stage: llmkit.ErrorStageUpstream, StatusCode: status, Code: code, Message: message}
	}
	stream := func(code, message string) error {
		return &llmkit.Error{Stage: llmkit.ErrorStageStream, Code: code, Message: message}
	}
	for _, tt := range []struct {
		name     string
		err      error
		keywords []string
		want     bool
	}{
		{"code only", upstream(400, "invalid_encrypted_content", ""), nil, true},
		{"wrapped text", fmt.Errorf("wrapped: %w", upstream(400, "", "-4003 INVALID_ENCRYPTED_CONTENT")), nil, true},
		{"stream message", stream("", "Encrypted Reasoning was created for a different account"), nil, true},
		{"not issued", upstream(400, "", "Encrypted Content abc was not issued to this caller"), nil, true},
		{"expired", stream("", "encrypted_content has expired"), nil, true},
		{"unverified", stream("", "encrypted content could not be verified"), nil, true},
		{"configured numeric code", stream("-4003", "invalid data"), []string{"-4003"}, true},
		{"configured text", upstream(400, "", "Gateway Cannot Decode Reasoning"), []string{" ", "cannot decode reasoning"}, true},
		{"ordinary bad request", upstream(400, "invalid_request", "invalid parameter"), []string{"", " "}, false},
		{"429", upstream(429, "invalid_encrypted_content", ""), nil, false},
		{"empty response", stream("empty_response", "empty response"), nil, false},
		{"connection error", &llmkit.Error{Stage: llmkit.ErrorStageConnect, Message: "encrypted reasoning"}, nil, false},
		{"cancel", &llmkit.Error{Stage: llmkit.ErrorStageStream, Code: "invalid_encrypted_content", Cause: context.Canceled}, nil, false},
		{"timeout", &llmkit.Error{Stage: llmkit.ErrorStageStream, Code: "invalid_encrypted_content", Cause: context.DeadlineExceeded}, nil, false},
		{"generic error", errors.New("invalid_encrypted_content"), nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := isEncryptedReasoningRejected(tt.err, tt.keywords); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
