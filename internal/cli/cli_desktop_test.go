//go:build linux || darwin

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/openvaala/pkg/defs"
)

// TestDesktopForwardCommand 验证宿主查找顺序、原样参数和退出码。
func TestDesktopForwardCommand(t *testing.T) {
	// 1. 子进程执行真实转发，避免 syscall.Exec 替换测试进程。
	if os.Getenv("OPENVAALA_TEST_DESKTOP_FORWARD") == "1" {
		command := NewDesktopForwardCommand()
		command.SilenceErrors, command.SilenceUsage = true, true
		command.SetArgs([]string{os.Getenv("OPENVAALA_TEST_DESKTOP_MODE"), "--session-version", "1", "two words", "--", "-literal"})
		if err := command.ExecuteContext(t.Context()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	// 2. 为每个查找位置放置不同的桌面宿主。
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		locations []string
		want      string
	}{
		{"sibling wins", []string{"sibling", "PATH", "home"}, "sibling"},
		{"PATH fallback", []string{"PATH", "home"}, "PATH"},
		{"home fallback", []string{"home"}, "home"},
		{"no version probe outside stdio", []string{"sibling"}, "sibling"},
		{"reject current directory from PATH", []string{"PATH", "home"}, "home"},
		{"envd missing", nil, ""},
		{"envd points to self", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			directories := map[string]string{"sibling": filepath.Join(root, "app's dir"), "PATH": filepath.Join(root, "path bin"), "home": filepath.Join(root, "home dir", ".local", "bin")}
			for _, dir := range directories {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			program := filepath.Join(directories["sibling"], "openvaala")
			if err := os.WriteFile(program, self, 0700); err != nil {
				t.Fatal(err)
			}
			if tc.name == "envd points to self" {
				if err := os.Symlink(program, filepath.Join(directories["sibling"], "openvaala-envd")); err != nil {
					t.Fatal(err)
				}
			}
			for _, location := range tc.locations {
				script := "#!/bin/sh\nprintf '%s\\n' '" + location + "' \"$@\"\nexit 37\n"
				if location == "sibling" {
					script = "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'openvaala-envd version v0.11.5'; exit 0; fi\n" + strings.TrimPrefix(script, "#!/bin/sh\n")
				}
				if err := os.WriteFile(filepath.Join(directories[location], "openvaala-envd"), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), program, "-test.run=^TestDesktopForwardCommand$")
			path := directories["PATH"]
			if tc.name == "reject current directory from PATH" {
				cmd.Dir = path
				path = "."
			}
			mode := "stdio"
			if tc.name == "no version probe outside stdio" {
				mode = "env"
			}
			cmd.Env = append(os.Environ(), "GODEBUG=execerrdot=1", "OPENVAALA_TEST_DESKTOP_FORWARD=1", "OPENVAALA_TEST_DESKTOP_MODE="+mode, "HOME="+filepath.Join(root, "home dir"), "PATH="+path)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			var exit *exec.ExitError
			if err := cmd.Run(); !errors.As(err, &exit) {
				t.Fatalf("expected child exit: %v", err)
			}
			if tc.want != "" {
				var report string
				if mode == "stdio" {
					version := ""
					if tc.want == "sibling" {
						version = "v0.11.5"
					}
					host, err := filepath.EvalSymlinks(filepath.Join(directories[tc.want], "openvaala-envd"))
					if err != nil {
						t.Fatal(err)
					}
					report = desktopwire.ProcessVersionPrefix + version + "\t" + host + "\n"
				}
				if exit.ExitCode() != 37 || stdout.String() != tc.want+"\nenvd\ndesktop\n"+mode+"\n--session-version\n1\ntwo words\n--\n-literal\n" || stderr.String() != report {
					t.Fatalf("exit=%d stdout=%q stderr=%q", exit.ExitCode(), stdout.String(), stderr.String())
				}
				return
			}
			var failure desktopwire.DesktopError
			line, ok := strings.CutPrefix(strings.TrimSuffix(stderr.String(), "\n"), "openvaala-envd-error: ")
			if exit.ExitCode() != 1 || !ok || strings.Count(stderr.String(), "\n") != 1 || stdout.Len() != 0 || json.Unmarshal([]byte(line), &failure) != nil || failure.Code != desktopwire.DesktopErrorEnvdMissing || failure.Message != "openvaala-envd not found" || failure.InstallCommand != defs.GetEnvdInstallCommand(defs.GetBuildVersion()) {
				t.Fatalf("exit=%d stdout=%q stderr=%q", exit.ExitCode(), stdout.String(), stderr.String())
			}
		})
	}
}
