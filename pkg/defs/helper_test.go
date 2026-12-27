package defs

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestEnvdUpgradeCommand(t *testing.T) {
	for _, tc := range []struct{ version, path string }{
		{"dev", "/opt/openvaala-envd"},
		{"v0.11.6+dirty", "/opt/openvaala-envd"},
		{"v0.11.6", "./openvaala-envd"},
		{"v0.11.6", "/opt/unsafe\npath"},
	} {
		if command := GetEnvdUpgradeCommand(tc.version, tc.path); command != "" {
			t.Errorf("generated upgrade command for %q, %q", tc.version, tc.path)
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("POSIX update command")
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(sleep)
	if err != nil {
		t.Fatal(err)
	}
	const replacement = "#!/bin/sh\necho upgraded\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/VaalaCat/openvaala/releases/download/v0.11.6/openvaala-envd-") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(replacement))
	}))
	defer server.Close()
	for _, shell := range []string{"sh", "bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("%s not installed", shell)
			}
			path := filepath.Join(t.TempDir(), `openvaala envd's\binary`)
			if err := os.WriteFile(path, original, 0700); err != nil {
				t.Fatal(err)
			}
			process := exec.CommandContext(t.Context(), path, "60")
			if err := process.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = process.Process.Kill(); _ = process.Wait() }()
			command := strings.Replace(GetEnvdUpgradeCommand("v0.11.6", path), "https://github.com", server.URL, 1)
			if out, err := exec.CommandContext(t.Context(), shell, "-c", command).CombinedOutput(); err != nil {
				t.Fatalf("upgrade: %v: %s", err, out)
			}
			if out, err := exec.CommandContext(t.Context(), path).Output(); err != nil || string(out) != "upgraded\n" {
				t.Fatalf("new executable: %v: %q", err, out)
			}
		})
	}
}

func TestEnvdConnectCommands(t *testing.T) {
	for _, tc := range []struct{ version, docker, module, release string }{
		{"v0.10.0", "v0.10.0", "v0.10.0", "download/v0.10.0"},
		{"v0.10.0-dev", "alpha", "latest", "latest/download"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			const link = "https://serve.test/#token=a'b"
			const sh = `'https://serve.test/#token=a'"'"'b'`
			const ps = `'https://serve.test/#token=a''b'`
			got := GetEnvdConnectOptions(tc.version, link)
			want := []ExecutorConnectOption{
				{Environment: EnvdEnvironmentLinux, InstallCommand: GetEnvdInstallCommand(tc.version), ConnectCommand: `~/.local/bin/openvaala-envd envd connect ` + sh, AutoStartConnectCommand: `~/.local/bin/openvaala-envd envd connect --install ` + sh},
				{Environment: EnvdEnvironmentMac, InstallCommand: GetEnvdInstallCommand(tc.version), ConnectCommand: `~/.local/bin/openvaala-envd envd connect ` + sh},
				{Environment: EnvdEnvironmentWindows, InstallCommand: `$arch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant(); if ($arch -eq 'x64') { $arch = 'amd64' }; $dir = Join-Path $env:LOCALAPPDATA 'OpenVaala'; New-Item -ItemType Directory -Force $dir | Out-Null; Invoke-WebRequest -Uri "https://github.com/VaalaCat/openvaala/releases/` + tc.release + `/openvaala-envd-windows-$arch.exe" -OutFile (Join-Path $dir 'openvaala-envd.exe')`, ConnectCommand: `& "$env:LOCALAPPDATA\OpenVaala\openvaala-envd.exe" envd connect ` + ps},
				{Environment: EnvdEnvironmentDocker, ConnectCommand: `docker run -d --name openvaala-envd --restart unless-stopped vaalacat/openvaala:` + tc.docker + ` envd connect ` + sh},
				{Environment: EnvdEnvironmentGo, InstallCommand: `go install github.com/VaalaCat/openvaala/cmd/openvaala-envd@` + tc.module, ConnectCommand: `openvaala-envd envd connect ` + sh},
				{Environment: EnvdEnvironmentOpenVaala, ConnectCommand: `openvaala envd connect ` + sh},
			}
			if !slices.Equal(got, want) {
				t.Fatalf("options = %+v, want %+v", got, want)
			}
		})
	}
}

func TestEnvdInstallCommand(t *testing.T) {
	for _, tc := range []struct{ version, release string }{
		{"v0.10.0", "download/v0.10.0"},
		{"v0.10.3-dev-08", "latest/download"},
		{"v0.10.0-rc.1", "latest/download"},
		{"dev", "latest/download"},
		{"v0.0.0-20261224000000-abcdef123456", "latest/download"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			command := GetEnvdInstallCommand(tc.version)
			if strings.ContainsAny(command, "\r\n") || !strings.Contains(command, "/releases/"+tc.release+"/openvaala-envd-") {
				t.Fatal(command)
			}
		})
	}
	t.Run("shell with spaces in HOME", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "home with spaces")
		bin := t.TempDir()
		for name, body := range map[string]string{
			"uname": `case "$1" in -s) echo Linux;; -m) echo x86_64;; *) exit 1;; esac`,
			"curl":  `test "$1" = -fL && test "$2" = -o && test "$4" = 'https://github.com/VaalaCat/openvaala/releases/download/v0.10.0/openvaala-envd-linux-amd64' && printf fixture > "$3"`,
		} {
			if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("/bin/sh", "-c", GetEnvdInstallCommand("v0.10.0"))
		cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+bin+":/usr/bin:/bin")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		file, err := os.Stat(filepath.Join(home, ".local", "bin", "openvaala-envd"))
		if err != nil || file.Mode().Perm()&0100 == 0 {
			t.Fatal("missing executable", err)
		}
	})
}
