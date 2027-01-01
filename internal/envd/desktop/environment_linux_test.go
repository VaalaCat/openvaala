//go:build linux && !android

package desktop

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/openvaala/pkg/defs"
)

func TestMain(m *testing.M) {
	ctx := context.Background()
	switch strings.Join(os.Args[1:], " ") {
	case "desktop virtual":
		if err := runVirtualDesktop(ctx); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	case "fixture env":
		env, err := getDesktopEnvironment(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := json.NewEncoder(os.Stdout).Encode(env); err != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func TestDesktopEnvironment(t *testing.T) {
	if os.Getenv("OV_DESKTOP_SMOKE") != "1" {
		t.Run("own X11", func(t *testing.T) {
			t.Setenv("WAYLAND_DISPLAY", "")
			if os.Getenv("XAUTHORITY") == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("XAUTHORITY", filepath.Join(home, ".Xauthority"))
			}
			want := selectDesktopEnvironment(os.Environ())
			if !isDesktopReachable(t.Context(), want, false) {
				t.Skip("the current DISPLAY is not a reachable local X11 display")
			}
			t.Setenv("HOME", t.TempDir())
			got, err := getDesktopEnvironment(t.Context())
			if err != nil || !maps.Equal(got, want) {
				t.Fatalf("own desktop: got %v, %v; want %v", got, err, want)
			}
		})
		return
	}
	setupVirtualTest(t)
	for _, tc := range []struct {
		name  string
		check func(*testing.T)
	}{
		{"missing software", func(t *testing.T) {
			t.Setenv("PATH", t.TempDir())
			_, err := getDesktopEnvironment(t.Context())
			var desktopErr *desktopwire.DesktopError
			if !errors.As(err, &desktopErr) || desktopErr.Code != desktopwire.DesktopErrorEnvironmentMissing || desktopErr.InstallCommand == "" {
				t.Fatalf("missing software error: %v", err)
			}
		}},
		{"own X11 beats another candidate", func(t *testing.T) {
			startFixtureDisplay(t, true)
			env := startFixtureDisplay(t, false)
			for name, value := range env {
				t.Setenv(name, value)
			}
			t.Setenv("UNRELATED_CONFIG", "not a desktop variable")
			got, err := getDesktopEnvironment(t.Context())
			if err != nil || !maps.Equal(got, env) {
				t.Fatalf("own desktop: got %v, %v; want %v", got, err, env)
			}
		}},
		{"other same UID process", func(t *testing.T) {
			startFixtureDisplay(t, false)
			env := startFixtureDisplay(t, true)
			t.Setenv("DISPLAY", ":65534")
			t.Setenv("XAUTHORITY", filepath.Join(t.TempDir(), "not-its-cookie"))
			got, err := getDesktopEnvironment(t.Context())
			if err != nil || !maps.Equal(got, env) {
				t.Fatalf("other desktop: got %v, %v; want %v", got, err, env)
			}
		}},
		{"forwarded display only, then prefer login", func(t *testing.T) {
			bare := startFixtureDisplay(t, false)
			t.Setenv("DISPLAY", "localhost:10.0")
			env, err := getDesktopEnvironment(t.Context())
			if err != nil || env["DISPLAY"] == "localhost:10.0" || env["DISPLAY"] == bare["DISPLAY"] || env["XDG_SESSION_TYPE"] != "x11" {
				t.Fatalf("virtual desktop after forwarded display: %v, %v", env, err)
			}
			t.Cleanup(func() { logoutVirtualDesktop(t, env) })
			login := startFixtureDisplay(t, true)
			for name, value := range env {
				t.Setenv(name, value)
			}
			got, err := getDesktopEnvironment(t.Context())
			if err != nil || !maps.Equal(got, login) {
				t.Fatalf("login did not take precedence: got %v, %v; want %v", got, err, login)
			}
		}},
	} {
		t.Run(tc.name, tc.check)
	}
}

func TestDesktopInstallCommand(t *testing.T) {
	for _, tc := range []struct{ name, release, command string }{
		{"Debian", "ID=debian\nVERSION_ID=12", "sudo apt update && sudo env DEBIAN_FRONTEND=noninteractive apt install -y xvfb xfce4 xfce4-terminal dbus-x11"},
		{"Ubuntu", "ID=ubuntu\nVERSION_ID=\"24.04\"", "sudo apt update && sudo env DEBIAN_FRONTEND=noninteractive apt install -y xvfb xfce4 xfce4-terminal dbus-x11"},
		{"Fedora", "ID=fedora", "sudo dnf install -y xorg-x11-server-Xvfb @xfce-desktop-environment xfce4-terminal dbus-x11"},
		{"AlmaLinux 9", "ID=\"almalinux\"\nVERSION_ID=\"9.7\"", "sudo dnf install -y epel-release && sudo dnf install -y xorg-x11-server-Xvfb @Xfce xfce4-terminal dbus-x11"},
		{"AlmaLinux 10", "ID=almalinux\nVERSION_ID=10.1", ""},
		{"Alpine", "ID=alpine", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := defs.GetDesktopEnvironmentInstallCommand(tc.release); got != tc.command {
				t.Fatalf("install command %q; want %q", got, tc.command)
			}
		})
	}
	if os.Getenv("OV_DESKTOP_SMOKE") == "1" {
		release, err := os.ReadFile("/etc/os-release")
		if err != nil {
			t.Fatal(err)
		}
		got := defs.GetDesktopEnvironmentInstallCommand(string(release))
		if got == "" {
			t.Fatalf("no install command for tested release %q", release)
		}
		t.Logf("verified install command: %s", got)
	}
}

func TestConnectXDisplay(t *testing.T) {
	for i, tc := range []struct {
		name            string
		abstract, stale bool
	}{
		{"missing file", true, false},
		{"stale file", true, true},
		{"file only", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const setupSize = 40
			display := 10000000 + os.Getpid()*10 + i
			path := fmt.Sprintf("/tmp/.X11-unix/X%d", display)
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("test display path already in use: %s", path)
			}
			listen := func(address string) *net.UnixListener {
				listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = listener.Close() })
				return listener
			}
			if tc.stale {
				listener := listen(path)
				listener.SetUnlinkOnClose(false)
				_ = listener.Close()
				t.Cleanup(func() { _ = os.Remove(path) })
			}
			address := path
			if tc.abstract {
				address = "@" + address
			}
			listener := listen(address)
			t.Setenv("XAUTHORITY", filepath.Join(t.TempDir(), "missing"))
			go func() {
				conn, err := listener.AcceptUnix()
				if err != nil {
					return
				}
				defer conn.Close()
				if _, err := io.ReadFull(conn, make([]byte, 12)); err != nil {
					return
				}
				var setup [setupSize]byte
				setup[0], setup[2], setup[6] = 1, 11, (setupSize-8)/4
				binary.LittleEndian.PutUint32(setup[12:16], 0x200000)
				binary.LittleEndian.PutUint32(setup[16:20], 0x1fffff)
				_, _ = conn.Write(setup[:])
				_, _ = io.Copy(io.Discard, conn)
			}()
			x, err := connectXDisplay(t.Context(), map[string]string{"DISPLAY": fmt.Sprintf(":%d", display), "XAUTHORITY": os.Getenv("XAUTHORITY")})
			if err != nil {
				t.Fatal(err)
			}
			x.Close()
		})
	}
}

func startFixtureDisplay(t *testing.T, withWindowManager bool) map[string]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	authority := filepath.Join(t.TempDir(), "fixture.Xauthority")
	cookie := []byte("fixture-test-123")
	if err := os.WriteFile(authority, xAuthorityRecord(65535, "", "", cookie), 0600); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	xvfb := exec.Command("Xvfb", "-displayfd", "3", "-screen", "0", "800x600x24", "-nolisten", "tcp", "-auth", authority, "-noreset")
	xvfb.ExtraFiles = []*os.File{w}
	err = xvfb.Start()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { xvfb.Process.Signal(syscall.SIGTERM); xvfb.Wait() })
	display, err := readStartupLine(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authority, xAuthorityRecord(256, host, display, cookie), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"DISPLAY": ":" + display, "XAUTHORITY": authority, "XDG_SESSION_TYPE": "x11"}
	holder := exec.Command("sleep", "60")
	holder.Env = virtualProcessEnvironment(env, "")
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Process.Kill(); holder.Wait() })
	if !isDesktopReachable(ctx, env, false) {
		t.Fatal("fixture Xvfb not reachable")
	}
	if withWindowManager {
		wm := exec.Command("dbus-run-session", "--", "xfwm4", "--compositor=off")
		wm.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		wm.Env = virtualProcessEnvironment(env, "")
		wm.Stderr = os.Stderr
		if err := wm.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { syscall.Kill(-wm.Process.Pid, syscall.SIGTERM); wm.Wait() })
		waitForTest(t, "fixture window manager", func() bool {
			return isDesktopReachable(t.Context(), env, true)
		})
	}
	return env
}
