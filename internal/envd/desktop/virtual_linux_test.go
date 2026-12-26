//go:build linux && !android

package desktop

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jezek/xgb/xproto"
)

// TestVirtualDesktopLocale 检查虚拟桌面的字符集及同一组变量的导出。
func TestVirtualDesktopLocale(t *testing.T) {
	for _, tc := range []struct {
		name, lang, ctype, all, want string
	}{
		{"unset", "", "", "", "C.UTF-8"},
		{"LANG=C", "C", "", "", "C.UTF-8"},
		{"LC_ALL=C wins", "zh_CN.UTF-8", "zh_CN.UTF-8", "C", "C.UTF-8"},
		{"LC_CTYPE=C wins", "zh_CN.UTF-8", "C", "", "C.UTF-8"},
		{"preserve language", "zh_CN.UTF-8", "", "", "zh_CN.UTF-8"},
		{"LC_CTYPE UTF-8 wins", "C", "zh_CN.utf8", "", "zh_CN.utf8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 从启动环境选值，并用另一套登录环境读取导出的设置。
			t.Setenv("LANG", tc.lang)
			t.Setenv("LC_CTYPE", tc.ctype)
			t.Setenv("LC_ALL", tc.all)
			env := map[string]string{"DISPLAY": ":91"}
			setVirtualDesktopLocale(env)
			for _, setup := range []struct {
				env    []string
				script string
			}{
				{virtualProcessEnvironment(env, "/etc/xdg"), ""},
				{[]string{"LANG=C", "LC_CTYPE=C", "LC_ALL=C"}, quoteDesktopEnvironment(env)},
			} {
				cmd := exec.CommandContext(t.Context(), "sh", "-c", setup.script+`printf '%s' "${LC_ALL:-${LC_CTYPE:-${LANG:-C}}}"`)
				cmd.Env = setup.env
				out, err := cmd.Output()
				if err != nil || string(out) != tc.want {
					t.Fatalf("effective locale = %q, want %q: %v", out, tc.want, err)
				}
			}
		})
	}
}

func TestVirtualDesktop(t *testing.T) {
	setupVirtualTest(t)
	// 两个接入进程同时打开；每个接入成功后独立退出。
	type result struct {
		env map[string]string
		err error
	}
	opened := make(chan result, 2)
	for range 2 {
		go func() {
			env, err := requestDesktop(t.Context())
			opened <- result{env, err}
		}()
	}
	a, b := <-opened, <-opened
	if a.err != nil || b.err != nil || !maps.Equal(a.env, b.env) {
		t.Fatalf("two opens did not share one session: %v / %v", a, b)
	}
	t.Cleanup(func() { logoutVirtualDesktop(t, a.env) })
	xvfbPID := readTestXvfbPID(t, a.env, true)
	for range 2 {
		got, err := requestDesktop(t.Context())
		if err != nil || !maps.Equal(got, a.env) || readTestXvfbPID(t, got, true) != xvfbPID {
			t.Fatalf("reopen lost desktop or PID: %v, %v", got, err)
		}
	}
	t.Logf("reopened %s at Xvfb PID %d", a.env["DISPLAY"], xvfbPID)
	if !strings.Contains(commandOutput(t, a.env, "xdpyinfo"), "1920x1080 pixels") {
		t.Fatal("not a 1920×1080 X11 display")
	}
	n, _ := strconv.Atoi(strings.TrimPrefix(a.env["DISPLAY"], ":"))
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", 6000+n), time.Second); err == nil {
		c.Close()
		t.Fatal("private Xvfb listens on TCP")
	}
	dir, _ := desktopStateDirectory()
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("private state directory permissions: %v, %v", info, err)
	}
	cookie := readXCookie(a.env["XAUTHORITY"], strconv.Itoa(n))
	info, err = os.Stat(a.env["XAUTHORITY"])
	if len(cookie) != 16 || err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("Xauthority does not contain a private 16-byte cookie: %v, %v", info, err)
	}
	bad := maps.Clone(a.env)
	bad["XAUTHORITY"] = filepath.Join(t.TempDir(), "wrong-cookie")
	wrong := make([]byte, 16)
	if _, err := rand.Read(wrong); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad["XAUTHORITY"], xAuthorityRecord(65535, "", "", wrong), 0600); err != nil {
		t.Fatal(err)
	}
	if isDesktopReachable(t.Context(), bad, false) {
		t.Fatal("Xvfb accepted wrong cookie")
	}
	t.Run("paused Xvfb is reused", func(t *testing.T) {
		if err := syscall.Kill(xvfbPID, syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		defer syscall.Kill(xvfbPID, syscall.SIGCONT)
		go func() {
			got, err := requestDesktop(t.Context())
			opened <- result{got, err}
		}()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case got := <-opened:
			t.Fatalf("attach returned while the Xvfb was paused: %v", got)
		case <-timer.C:
		}
		if readTestXvfbPID(t, a.env, true) != xvfbPID {
			t.Fatal("paused Xvfb was replaced")
		}
		if err := syscall.Kill(xvfbPID, syscall.SIGCONT); err != nil {
			t.Fatal(err)
		}
		got := <-opened
		if got.err != nil || !maps.Equal(got.env, a.env) || readTestXvfbPID(t, a.env, true) != xvfbPID {
			t.Fatalf("attach did not recover the original Xvfb: %v", got)
		}
	})
	t.Run("duplicate virtual command leaves files unchanged", func(t *testing.T) {
		paths := []string{filepath.Join(dir, virtualStateFile), a.env["XAUTHORITY"]}
		before := make([][]byte, len(paths))
		for i, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			before[i] = data
		}
		bin, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, bin, "envd", "desktop", "virtual").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "a virtual desktop is already running") {
			t.Fatalf("duplicate virtual command: %v: %s", err, out)
		}
		for i, path := range paths {
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before[i], after) {
				t.Fatalf("duplicate command changed %s: %v", path, err)
			}
		}
	})
	logoutVirtualDesktop(t, a.env)
	if err := syscall.Kill(xvfbPID, 0); err == nil {
		t.Fatalf("Xvfb PID %d survived logout", xvfbPID)
	}
	newEnv, err := requestDesktop(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logoutVirtualDesktop(t, newEnv) })
	if string(readXCookie(newEnv["XAUTHORITY"], strings.TrimPrefix(newEnv["DISPLAY"], ":"))) == string(cookie) {
		t.Fatal("new desktop reused authentication cookie")
	}
	for _, target := range []string{"dbus-run-session", "Xvfb"} {
		t.Run("recover after killing "+target, func(t *testing.T) {
			oldEnv := newEnv
			xvfb := readTestXvfbPID(t, oldEnv, true)
			supervisor, err := syscall.Getpgid(xvfb)
			if err != nil {
				t.Fatal(err)
			}
			runner := testProcessChild(t, supervisor, "dbus-run-session")
			bus := testProcessChild(t, runner, "dbus-daemon")
			pid := runner
			if target == "Xvfb" {
				pid = xvfb
			}
			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			waitForTest(t, "crashed desktop processes and files to disappear", func() bool {
				_, stateErr := os.Stat(filepath.Join(dir, virtualStateFile))
				_, authErr := os.Stat(oldEnv["XAUTHORITY"])
				return os.IsNotExist(stateErr) && os.IsNotExist(authErr) &&
					syscall.Kill(supervisor, 0) == syscall.ESRCH && syscall.Kill(xvfb, 0) == syscall.ESRCH &&
					syscall.Kill(runner, 0) == syscall.ESRCH && syscall.Kill(bus, 0) == syscall.ESRCH
			})
			newEnv, err = requestDesktop(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if newPID := readTestXvfbPID(t, newEnv, true); newPID == xvfb || maps.Equal(newEnv, oldEnv) {
				t.Fatalf("reused the crashed session instead of opening another: %v", newEnv)
			}
			t.Logf("%s PID %d killed; desktop processes and files removed, new desktop ready", target, pid)
		})
	}
}

func TestVirtualDesktopIdle(t *testing.T) {
	setupVirtualTest(t)
	for _, tc := range []struct {
		name string
		set  bool
	}{{"unset config home", false}, {"user config home", true}} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv("XDG_CONFIG_HOME", filepath.Join(os.Getenv("HOME"), "user-config"))
			}
			env, err := requestDesktop(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { logoutVirtualDesktop(t, env) })
			// 等桌面元素实际出现，再测自动启动和抓图。
			waitForTest(t, "XFCE panel and desktop", func() bool { return testHasProcess("xfce4-panel") && testHasProcess("xfdesktop") })
			time.Sleep(time.Second)
			if path := os.Getenv("OV_DESKTOP_PNG"); !tc.set && path != "" {
				saveX11PNG(t, env, path)
			}
			processes := commandOutput(t, nil, "ps", "-u", strconv.Itoa(os.Getuid()), "-o", "args=")
			lockProc := regexp.MustCompile(`(?m)^(?:[^ ]*/)?(?:light-locker|xfce4-screensaver|xscreensaver|xfce4-power-manager)(?: |$)`)
			if lockProc.MatchString(processes) {
				t.Fatalf("idle autostart still active: %s", lockProc.FindString(processes))
			}
			q := commandOutput(t, env, "xset", "q")
			if !regexp.MustCompile(`timeout: +0 +cycle:`).MatchString(q) || !regexp.MustCompile(`DPMS is Disabled|does not have the DPMS Extension`).MatchString(q) {
				t.Fatalf("screen saver or DPMS enabled: %s", q)
			}
			t.Logf("idle assertions after: no locker; %s; %s", regexp.MustCompile(`timeout: *[^\n]*`).FindString(q), regexp.MustCompile(`DPMS is Disabled|does not have the DPMS Extension`).FindString(q))
			verifyIdleInput(t, env)
		})
	}
}

func setupVirtualTest(t *testing.T) {
	t.Helper()
	if os.Getenv("OV_DESKTOP_SMOKE") != "1" {
		t.Skip("requires an isolated Linux smoke container and an unused user session")
	}
	home, err := os.MkdirTemp("", "ov-desktop-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		waitForTest(t, "removal of temporary XFCE HOME", func() bool { return os.RemoveAll(home) == nil })
	})
	t.Setenv("HOME", home)
	previous, hasConfig := os.LookupEnv("XDG_CONFIG_HOME")
	for _, name := range desktopVariables {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	t.Setenv("XDG_CONFIG_HOME", previous)
	if !hasConfig {
		os.Unsetenv("XDG_CONFIG_HOME")
	}
}

func requestDesktop(ctx context.Context) (map[string]string, error) {
	bin, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, "fixture", "env")
	out, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			state, _ := desktopStateDirectory()
			log, _ := os.ReadFile(filepath.Join(state, "virtual.log"))
			return nil, fmt.Errorf("%w: %s\n%s", err, exit.Stderr, log)
		}
		return nil, err
	}
	var env map[string]string
	return env, json.Unmarshal(out, &env)
}

func logoutVirtualDesktop(t *testing.T, env map[string]string) {
	t.Helper()
	dir, _ := desktopStateDirectory()
	statePath := filepath.Join(dir, virtualStateFile)
	if _, err := os.Stat(statePath); os.IsNotExist(err) {
		return
	}
	pid := readTestXvfbPID(t, env, false)
	waitForTest(t, "XFCE session manager idle (GetState=1)", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "gdbus", "call", "--session", "--dest", "org.xfce.SessionManager", "--object-path", "/org/xfce/SessionManager", "--method", "org.xfce.Session.Manager.GetState")
		cmd.Env = virtualProcessEnvironment(env, "")
		out, err := cmd.Output()
		return err == nil && strings.TrimSpace(string(out)) == "(uint32 1,)"
	})
	commandOutput(t, env, "xfce4-session-logout", "--logout", "--fast")
	waitForTest(t, "Xvfb exit and state file removal", func() bool { _, err := os.Stat(statePath); return os.IsNotExist(err) && syscall.Kill(pid, 0) != nil })
	t.Logf("logout removed %s and reaped Xvfb PID %d", statePath, pid)
}

func readTestXvfbPID(t *testing.T, env map[string]string, expectOnlyOne bool) int {
	t.Helper()
	var count, virtualPID int
	for _, proc := range userProcessDirectories() {
		data, _ := os.ReadFile(filepath.Join(proc, "cmdline"))
		args := strings.Split(string(data), "\x00")
		if filepath.Base(args[0]) != "Xvfb" {
			continue
		}
		count++
		for i := range len(args) - 1 {
			if args[i] == "-auth" && args[i+1] == env["XAUTHORITY"] {
				virtualPID, _ = strconv.Atoi(filepath.Base(proc))
				break
			}
		}
	}
	if virtualPID <= 1 || expectOnlyOne && count != 1 {
		t.Fatalf("expected private Xvfb process (only one = %t), found PID %d out of %d Xvfb processes", expectOnlyOne, virtualPID, count)
	}
	return virtualPID
}

func testProcessChild(t *testing.T, parent int, name string) int {
	t.Helper()
	output := commandOutput(t, nil, "ps", "--ppid", strconv.Itoa(parent), "-o", "pid=,args=")
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || filepath.Base(fields[1]) != name {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err == nil {
			return pid
		}
	}
	t.Fatalf("no %s child under PID %d: %s", name, parent, output)
	return 0
}

func commandOutput(t *testing.T, env map[string]string, name string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if env != nil {
		cmd.Env = virtualProcessEnvironment(env, "")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v: %s", name, args, err, out)
	}
	return string(out)
}

func waitForTest(t *testing.T, condition string, ready func() bool) {
	t.Helper()
	until := time.Now().Add(8 * time.Second)
	for time.Now().Before(until) {
		if ready() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", condition)
}

func testHasProcess(name string) bool {
	return exec.Command("pgrep", "-x", name).Run() == nil
}

func verifyIdleInput(t *testing.T, env map[string]string) {
	t.Helper()
	home := os.Getenv("HOME")
	if err := os.Remove(filepath.Join(home, "received")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	fixture := filepath.Join(home, "show-color")
	const script = `#!/bin/sh
printf '\033]11;#2857aa\007\033[2J\033[Hidle check > '
IFS= read -r input
printf '%s' "$input" >"$HOME/received"
sleep 3
`
	if err := os.WriteFile(fixture, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	terminal := exec.Command("xfce4-terminal", "--disable-server", "--title", "ov-idle-test-window", "--command", fixture)
	terminal.Env = virtualProcessEnvironment(env, "")
	if err := terminal.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { terminal.Process.Kill(); terminal.Wait() }()
	window := strings.TrimSpace(commandOutput(t, env, "xdotool", "search", "--sync", "--onlyvisible", "--name", "^ov-idle-test-window$"))
	commandOutput(t, env, "xdotool", "windowactivate", "--sync", window)
	commandOutput(t, env, "xset", "s", "activate")
	time.Sleep(time.Second)
	commandOutput(t, env, "xdotool", "key", "Shift_L")
	if focus := strings.TrimSpace(commandOutput(t, env, "xdotool", "getwindowfocus")); focus != window {
		t.Fatalf("lost focus: %s != %s", focus, window)
	}
	checkColorWindow(t, env, window)
	commandOutput(t, env, "xdotool", "type", "ov-idle-check")
	commandOutput(t, env, "xdotool", "key", "Return")
	waitForTest(t, "terminal received exact input", func() bool {
		got, _ := os.ReadFile(filepath.Join(home, "received"))
		return string(got) == "ov-idle-check"
	})
	wantConfig := os.Getenv("XDG_CONFIG_HOME")
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", readXFCEProcess(t, env)))
	if err != nil {
		t.Fatal(err)
	}
	var gotConfig string
	for _, line := range strings.Split(string(data), "\x00") {
		if v, ok := strings.CutPrefix(line, "XDG_CONFIG_HOME="); ok {
			gotConfig = v
		}
	}
	defaultConfig := filepath.Join(home, ".config")
	if gotConfig == "" {
		gotConfig = defaultConfig
	}
	if wantConfig == "" {
		wantConfig = defaultConfig
	}
	if gotConfig != wantConfig {
		t.Fatalf("XFCE effective config directory = %q; want %q", gotConfig, wantConfig)
	}
	dir, _ := desktopStateDirectory()
	for _, name := range []string{"light-locker.desktop", "xfce4-screensaver.desktop", "xscreensaver.desktop", "xfce4-power-manager.desktop"} {
		data, err := os.ReadFile(filepath.Join(dir, "xdg", "autostart", name))
		if err != nil || string(data) != "[Desktop Entry]\nHidden=true\n" {
			t.Fatalf("wrong override for %s: %v", name, err)
		}
		for _, config := range []string{defaultConfig, wantConfig} {
			if _, err := os.Stat(filepath.Join(config, "autostart", name)); !os.IsNotExist(err) {
				t.Fatalf("override escaped state directory: %s", name)
			}
		}
	}
	t.Logf("after forced saver and wake: focused %s, colored pixels, exact terminal input; XFCE config = %s", window, gotConfig)
}

func readXFCEProcess(t *testing.T, env map[string]string) int {
	t.Helper()
	for _, entry := range userProcessDirectories() {
		if readProcessDesktopEnvironment(entry)["DISPLAY"] != env["DISPLAY"] {
			continue
		}
		name, _ := os.ReadFile(filepath.Join(entry, "comm"))
		if strings.TrimSpace(string(name)) == "xfce4-session" {
			pid, _ := strconv.Atoi(filepath.Base(entry))
			return pid
		}
	}
	t.Fatal("no xfce4-session for virtual display")
	return 0
}

func checkColorWindow(t *testing.T, env map[string]string, window string) {
	t.Helper()
	conn, err := connectXDisplay(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	id, _ := strconv.ParseUint(window, 10, 32)
	geo, err := xproto.GetGeometry(conn, xproto.Drawable(id)).Reply()
	if err != nil {
		t.Fatal(err)
	}
	pixels, err := xproto.GetImage(conn, xproto.ImageFormatZPixmap, xproto.Drawable(geo.Root), 0, 0, 1920, 1080, ^uint32(0)).Reply()
	if err != nil {
		t.Fatal(err)
	}
	colored := 0
	for i := 0; i+3 < len(pixels.Data); i += 4 {
		b, g, r := pixels.Data[i], pixels.Data[i+1], pixels.Data[i+2]
		if b == 0xaa && g == 0x57 && r == 0x28 {
			colored++
		}
	}
	if colored < 100 {
		t.Fatalf("forced-saver screenshot has %d colored terminal pixels", colored)
	}
}

func saveX11PNG(t *testing.T, env map[string]string, path string) {
	t.Helper()
	conn, err := connectXDisplay(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	screen := xproto.Setup(conn).DefaultScreen(conn)
	frame, err := xproto.GetImage(conn, xproto.ImageFormatZPixmap, xproto.Drawable(screen.Root), 0, 0, screen.WidthInPixels, screen.HeightInPixels, ^uint32(0)).Reply()
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, int(screen.WidthInPixels), int(screen.HeightInPixels)))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = frame.Data[i+2], frame.Data[i+1], frame.Data[i], 255
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, img); err != nil {
		t.Fatal(err)
	}
}
