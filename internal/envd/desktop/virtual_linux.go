//go:build linux && !android

package desktop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/openvaala/pkg/defs"
)

const virtualStateFile = "session.json"
const virtualLockFile = "virtual.lock"
const virtualLogFile = "virtual.log"
const virtualStartupTimeout = 30 * time.Second

// runVirtualDesktop 持有一个 Xvfb 和 XFCE 会话，注销时回收状态和进程。
func runVirtualDesktop(ctx context.Context) error {
	// 1. 独占虚拟桌面状态目录，清理完文件和进程后再释放锁。
	dir, err := desktopStateDirectory()
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, virtualLockFile), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errors.New("a virtual desktop is already running")
		}
		return err
	}
	statePath := filepath.Join(dir, virtualStateFile)
	if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	defer os.Remove(statePath)
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	startup, cancelStartup := context.WithTimeout(ctx, virtualStartupTimeout)
	defer cancelStartup()

	// 2. 写入服务端授权记录，让 Xvfb 用 displayfd 选择空闲编号。
	authority := filepath.Join(dir, "Xauthority")
	cookie := make([]byte, 16)
	if _, err := rand.Read(cookie); err != nil {
		return err
	}
	if err := os.WriteFile(authority, xAuthorityRecord(65535, "", "", cookie), 0600); err != nil {
		return err
	}
	defer os.Remove(authority)
	displayReader, displayWriter, err := os.Pipe()
	if err != nil {
		return err
	}
	defer displayReader.Close()
	xvfb := exec.CommandContext(ctx, "Xvfb", "-displayfd", "3", "-screen", "0", "1920x1080x24", "-nolisten", "tcp", "-auth", authority, "-s", "0", "-dpms", "-noreset")
	xvfb.Cancel = func() error { return xvfb.Process.Signal(syscall.SIGTERM) }
	xvfb.WaitDelay = 2 * time.Second
	xvfb.ExtraFiles = []*os.File{displayWriter}
	xvfb.Stdout, xvfb.Stderr = os.Stdout, os.Stderr
	err = xvfb.Start()
	displayWriter.Close()
	if err != nil {
		return err
	}
	xvfbExited := make(chan struct{})
	go func() {
		_ = xvfb.Wait()
		cancel()
		close(xvfbExited)
	}()
	defer func() {
		cancel()
		<-xvfbExited
	}()
	line, err := readStartupLine(startup, displayReader)
	if err != nil {
		return fmt.Errorf("read Xvfb display number: %w", err)
	}
	if _, err := strconv.ParseUint(line, 10, 32); err != nil {
		return fmt.Errorf("invalid Xvfb display number: %w", err)
	}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	if err := os.WriteFile(authority, xAuthorityRecord(256, host, line, cookie), 0600); err != nil {
		return err
	}

	// 3. 启动 XFCE 和私有会话总线，只覆盖这块桌面的自动锁屏设置。
	configDirs, err := virtualXFCEConfigDirs(dir)
	if err != nil {
		return err
	}
	env := map[string]string{"DISPLAY": ":" + line, "XAUTHORITY": authority, "XDG_SESSION_TYPE": "x11"}
	setVirtualDesktopLocale(env)
	if path := os.Getenv("XDG_RUNTIME_DIR"); path != "" {
		env["XDG_RUNTIME_DIR"] = path
	}
	busReader, busWriter, err := os.Pipe()
	if err != nil {
		return err
	}
	defer busReader.Close()
	xfce := exec.CommandContext(ctx, "dbus-run-session", "--", "sh", "-c", `printf '%s\n' "$DBUS_SESSION_BUS_ADDRESS" >&3; exec 3>&-; exec startxfce4`)
	xfce.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	xfce.Cancel = func() error { return syscall.Kill(-xfce.Process.Pid, syscall.SIGTERM) }
	xfce.WaitDelay = 2 * time.Second
	xfce.Env = virtualProcessEnvironment(env, configDirs)
	xfce.ExtraFiles = []*os.File{busWriter}
	xfce.Stdout, xfce.Stderr = os.Stdout, os.Stderr
	err = xfce.Start()
	busWriter.Close()
	if err != nil {
		return err
	}
	xfceExited := make(chan struct{})
	var xfceErr error
	go func() {
		xfceErr = xfce.Wait()
		close(xfceExited)
	}()
	defer func() {
		_ = xfce.Cancel()
		<-xfceExited
	}()
	bus, err := readStartupLine(startup, busReader)
	if err != nil {
		return fmt.Errorf("read XFCE session bus: %w", err)
	}
	env["DBUS_SESSION_BUS_ADDRESS"] = bus
	if err := waitForXFCE(startup, env, xfceExited); err != nil {
		return err
	}

	// 4. 发布可用桌面，等待 XFCE 退出。
	state, err := json.Marshal(env)
	if err != nil {
		return err
	}
	pending := statePath + ".tmp"
	defer os.Remove(pending)
	if err := os.WriteFile(pending, state, 0600); err != nil {
		return err
	}
	if err := os.Rename(pending, statePath); err != nil {
		return err
	}
	<-xfceExited
	return xfceErr
}

// startVirtualDesktop 拉起不依赖请求标准流的虚拟桌面，等待状态发布。
func startVirtualDesktop(ctx context.Context, dir string) (map[string]string, error) {
	// 1. 检查启动依赖并准备独立日志。
	if err := checkVirtualDesktopDependencies(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bin, err := os.Executable()
	if err != nil {
		return nil, err
	}
	logPath := filepath.Join(dir, virtualLogFile)
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	input, err := os.Open(logPath)
	if err != nil {
		return nil, err
	}
	defer input.Close()

	// 2. 新会话持有 XFCE 和 Xvfb，调用方只等到桌面可连接。
	cmd := exec.Command(bin, "envd", "desktop", "virtual")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, log, log
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	timer := time.NewTimer(virtualStartupTimeout + time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-exited:
			return nil, fmt.Errorf("virtual XFCE exited before startup: %v (see %s)", err, logPath)
		case <-ctx.Done():
			_ = cmd.Process.Signal(syscall.SIGTERM)
			<-exited
			return nil, ctx.Err()
		case <-timer.C:
			_ = cmd.Process.Signal(syscall.SIGTERM)
			<-exited
			return nil, fmt.Errorf("virtual XFCE did not become ready (see %s)", logPath)
		case <-ticker.C:
			if env := readVirtualDesktop(dir); isDesktopReachable(ctx, env, false) {
				return env, nil
			}
		}
	}
}

// desktopStateDirectory 打开本用户的私有桌面状态目录。
func desktopStateDirectory() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".local", "state", "openvaala", "desktop")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

// readVirtualDesktop 读取已发布的桌面环境。
func readVirtualDesktop(dir string) map[string]string {
	data, err := os.ReadFile(filepath.Join(dir, virtualStateFile))
	if err != nil {
		return nil
	}
	var env map[string]string
	if json.Unmarshal(data, &env) != nil || env["XAUTHORITY"] != filepath.Join(dir, "Xauthority") {
		return nil
	}
	return env
}

// readStartupLine 读取子进程报告的一行启动结果。
func readStartupLine(ctx context.Context, reader *os.File) (string, error) {
	if deadline, ok := ctx.Deadline(); ok {
		_ = reader.SetReadDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { reader.Close() })
	defer stop()
	line, err := bufio.NewReader(reader).ReadString('\n')
	return strings.TrimSpace(line), err
}

// waitForXFCE 等待窗口管理器接管 X11 桌面。
func waitForXFCE(ctx context.Context, env map[string]string, exited <-chan struct{}) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-exited:
			return errors.New("XFCE exited before its window manager was ready")
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			conn, err := connectXDisplay(ctx, env)
			if err != nil {
				continue
			}
			ready := hasXWindowManager(conn)
			conn.Close()
			if ready {
				return nil
			}
		}
	}
}

// virtualXFCEConfigDirs 在私有状态目录覆盖虚拟会话的锁屏启动项。
func virtualXFCEConfigDirs(dir string) (string, error) {
	config := filepath.Join(dir, "xdg")
	autostart := filepath.Join(config, "autostart")
	if err := os.MkdirAll(autostart, 0700); err != nil {
		return "", err
	}
	for _, name := range []string{"light-locker.desktop", "xfce4-screensaver.desktop", "xscreensaver.desktop", "xfce4-power-manager.desktop"} {
		if err := os.WriteFile(filepath.Join(autostart, name), []byte("[Desktop Entry]\nHidden=true\n"), 0600); err != nil {
			return "", err
		}
	}
	previous := os.Getenv("XDG_CONFIG_DIRS")
	if previous == "" {
		previous = "/etc/xdg"
	}
	return config + ":" + previous, nil
}

// setVirtualDesktopLocale 记录 XFCE 和桌面命令共用的字符集设置。
func setVirtualDesktopLocale(env map[string]string) {
	// 1. 依次取 LC_ALL、LC_CTYPE、LANG 中第一个非空值。
	effective := ""
	for _, name := range virtualLocaleVariables {
		value := os.Getenv(name)
		env[name] = value
		if effective == "" {
			effective = value
		}
	}
	// 2. 保留已有的 UTF-8；否则用 C.UTF-8，并清掉会覆盖 LC_CTYPE 的 LC_ALL。
	_, encoding, _ := strings.Cut(effective, ".")
	encoding, _, _ = strings.Cut(encoding, "@")
	if !strings.EqualFold(encoding, "UTF-8") && !strings.EqualFold(encoding, "UTF8") {
		env["LC_ALL"] = ""
		env["LC_CTYPE"] = "C.UTF-8"
	}
}

// virtualProcessEnvironment 继承用户配置，替换会话相关环境变量。
func virtualProcessEnvironment(env map[string]string, configDirs string) []string {
	var entries []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if _, replaced := env[name]; replaced {
			continue
		}
		switch name {
		case "WAYLAND_DISPLAY", "DISPLAY", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "XDG_SESSION_TYPE", "SESSION_MANAGER", "XDG_CONFIG_DIRS":
			continue
		}
		entries = append(entries, entry)
	}
	entries = append(entries, "XDG_CONFIG_DIRS="+configDirs)
	for name, value := range env {
		if value != "" {
			entries = append(entries, name+"="+value)
		}
	}
	return entries
}

func xAuthorityRecord(family uint16, host, display string, cookie []byte) []byte {
	var out bytes.Buffer
	_ = binary.Write(&out, binary.BigEndian, family)
	for _, field := range [][]byte{[]byte(host), []byte(display), []byte("MIT-MAGIC-COOKIE-1"), cookie} {
		_ = binary.Write(&out, binary.BigEndian, uint16(len(field)))
		_, _ = out.Write(field)
	}
	return out.Bytes()
}

// checkVirtualDesktopDependencies 为缺少虚拟桌面软件的主机返回安装指引。
func checkVirtualDesktopDependencies() error {
	for _, bin := range []string{"Xvfb", "startxfce4", "dbus-run-session"} {
		if _, err := exec.LookPath(bin); err != nil {
			release, _ := os.ReadFile("/etc/os-release")
			install := defs.GetDesktopEnvironmentInstallCommand(string(release))
			if install == "" {
				return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorNotSupported, Message: "no graphical session and no supported virtual desktop install command"}
			}
			return &desktopwire.DesktopError{Code: desktopwire.DesktopErrorEnvironmentMissing, Message: "no graphical session; install Xvfb and XFCE", InstallCommand: install}
		}
	}
	return nil
}
