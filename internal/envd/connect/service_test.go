package connect

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestEnvdSystemdService 用临时配置和命令记录器检查用户服务的安装与卸载。
func TestEnvdSystemdService(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux systemd only")
	}
	for _, custom := range []bool{false, true} {
		name := "default"
		if custom {
			name = "custom"
		}
		t.Run(name, func(t *testing.T) {
			home, bin := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			logPath := filepath.Join(home, "systemctl.log")
			t.Setenv("CALL_LOG", logPath)
			for name, body := range map[string]string{"systemctl": `printf '%s\n' "$*" >> "$CALL_LOG"`, "loginctl": `exit 1`} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			defaultCfg := filepath.Join(home, ".config", "openvaala", "envd.yaml")
			cfg := defaultCfg
			if custom {
				cfg = filepath.Join(home, "machine %$2.yaml")
			}
			var diagnostic bytes.Buffer
			if err := installEnvdService(t.Context(), cfg, defaultCfg, &diagnostic); err != nil {
				t.Fatal(err)
			}
			units, err := os.ReadDir(filepath.Join(home, ".config", "systemd", "user"))
			if err != nil || len(units) != 1 {
				t.Fatalf("units=%v err=%v", units, err)
			}
			unit := units[0].Name()
			if (unit == "openvaala-envd.service") == custom {
				t.Fatalf("name %q", unit)
			}
			data, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", unit))
			if err != nil || !strings.Contains(string(data), ` envd connect --envd-config "`) || custom && !strings.Contains(string(data), `machine %%$$2.yaml`) {
				t.Fatalf("unit=%s err=%v", data, err)
			}
			if !strings.Contains(diagnostic.String(), "loginctl enable-linger") {
				t.Fatal(diagnostic.String())
			}
			if err := installEnvdService(t.Context(), cfg, defaultCfg, &diagnostic); err != nil {
				t.Fatal(err)
			}
			if err := uninstallEnvdService(t.Context(), cfg, defaultCfg); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(home, ".config", "systemd", "user", unit)); !os.IsNotExist(err) {
				t.Fatalf("unit remains: %v", err)
			}
			log, err := os.ReadFile(logPath)
			installCalls := "--user daemon-reload\n--user enable " + unit + "\n--user restart " + unit + "\n"
			if err != nil || string(log) != installCalls+installCalls+"--user disable --now "+unit+"\n--user daemon-reload\n" {
				t.Fatalf("systemctl: %s (%v)", log, err)
			}
			path := filepath.Join(home, ".config", "systemd", "user", unit)
			const foreign = "[Service]\nExecStart=/usr/bin/true\n"
			if err := os.WriteFile(path, []byte(foreign), 0600); err != nil {
				t.Fatal(err)
			}
			for _, err := range []error{installEnvdService(t.Context(), cfg, defaultCfg, &diagnostic), uninstallEnvdService(t.Context(), cfg, defaultCfg)} {
				if err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("foreign unit: %v", err)
				}
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != foreign {
				t.Fatalf("foreign unit changed: %s (%v)", data, err)
			}
		})
	}
}
