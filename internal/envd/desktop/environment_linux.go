//go:build linux && !android

package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

var localXDisplay = regexp.MustCompile(`^:([0-9]+)(\.[0-9]+)?$`)

// getDesktopEnvironment 选择本用户可连接的桌面，必要时启动私有 XFCE。
func getDesktopEnvironment(ctx context.Context) (map[string]string, error) {
	// 1. 在用户状态目录串行查找、复用和启动。
	directory, err := desktopStateDirectory()
	if err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(directory, "startup.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	// 2. 先试自身和同用户进程的完整环境，跳过本程序虚拟桌面。
	tried := make(map[[len(desktopVariables)]string]bool)
	try := func(env map[string]string, requireWindowManager bool) map[string]string {
		var key [len(desktopVariables)]string
		for i, name := range desktopVariables {
			key[i] = env[name]
		}
		if tried[key] || env["XAUTHORITY"] == filepath.Join(directory, "Xauthority") {
			return nil
		}
		tried[key] = true
		if isDesktopReachable(ctx, env, requireWindowManager) {
			return env
		}
		return nil
	}
	if env := try(selectDesktopEnvironment(os.Environ()), false); env != nil {
		return env, nil
	}
	for _, processDirectory := range userProcessDirectories() {
		if env := try(readProcessDesktopEnvironment(processDirectory), true); env != nil {
			return env, nil
		}
	}
	// 3. 复用私有桌面；已有会话暂时不可连时，等它恢复或完成清理。
	probe, cancelProbe := context.WithTimeout(ctx, virtualStartupTimeout)
	defer cancelProbe()
	virtualLock, err := os.OpenFile(filepath.Join(directory, virtualLockFile), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer virtualLock.Close()
	for {
		if env := readVirtualDesktop(directory); isDesktopReachable(probe, env, false) {
			return env, nil
		}
		err := syscall.Flock(int(virtualLock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			if err := syscall.Flock(int(virtualLock.Fd()), syscall.LOCK_UN); err != nil {
				return nil, err
			}
			return startVirtualDesktop(ctx, directory)
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, err
		}
		select {
		case <-probe.Done():
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("existing virtual desktop did not respond (see %s)", filepath.Join(directory, virtualLogFile))
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// userProcessDirectories 列出同 UID 进程的 proc 目录。
func userProcessDirectories() []string {
	entries, _ := os.ReadDir("/proc")
	var dirs []string
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			continue
		}
		dirs = append(dirs, filepath.Join("/proc", entry.Name()))
	}
	return dirs
}

// readProcessDesktopEnvironment 从单个进程读取桌面环境。
func readProcessDesktopEnvironment(directory string) map[string]string {
	data, err := os.ReadFile(filepath.Join(directory, "environ"))
	if err != nil {
		return nil
	}
	return selectDesktopEnvironment(strings.Split(string(data), "\x00"))
}

// selectDesktopEnvironment 只保留采集所需变量与本机 DISPLAY。
func selectDesktopEnvironment(entries []string) map[string]string {
	env := make(map[string]string, len(desktopVariables))
	for _, entry := range entries {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || value == "" || (name == "DISPLAY" && !localXDisplay.MatchString(value)) {
			continue
		}
		for _, wanted := range desktopVariables {
			if name == wanted {
				env[name] = value
				break
			}
		}
	}
	return env
}

// isDesktopReachable 能否连接候选环境中的本地桌面？
func isDesktopReachable(ctx context.Context, env map[string]string, requireWindowManager bool) bool {
	if display := env["WAYLAND_DISPLAY"]; display != "" {
		if !filepath.IsAbs(display) {
			if !filepath.IsAbs(env["XDG_RUNTIME_DIR"]) || filepath.Base(display) != display {
				return false
			}
			display = filepath.Join(env["XDG_RUNTIME_DIR"], display)
		}
		conn, err := (&net.Dialer{Timeout: 500 * time.Millisecond}).DialContext(ctx, "unix", display)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}
	conn, err := connectXDisplay(ctx, env)
	if err != nil {
		return false
	}
	defer conn.Close()
	return !requireWindowManager || hasXWindowManager(conn)
}

// hasXWindowManager 是否有窗口管理器在管理 X11 屏幕？
func hasXWindowManager(conn *xgb.Conn) bool {
	// 1. 查询根窗口上的标准窗口管理器属性。
	const property = "_NET_SUPPORTING_WM_CHECK"
	atom, err := xproto.InternAtom(conn, true, uint16(len(property)), property).Reply()
	if err != nil || atom.Atom == 0 {
		return false
	}
	root := xproto.Setup(conn).DefaultScreen(conn).Root
	value, err := xproto.GetProperty(conn, false, root, atom.Atom, xproto.AtomWindow, 0, 1).Reply()
	return err == nil && value.ValueLen == 1
}

// connectXDisplay 使用候选环境的授权文件连接本机 X Server。
func connectXDisplay(ctx context.Context, env map[string]string) (*xgb.Conn, error) {
	// 1. 从本地 DISPLAY 取 Unix socket 编号。
	display := localXDisplay.FindStringSubmatch(env["DISPLAY"])
	if len(display) == 0 {
		return nil, errors.New("no local X11 display")
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancelDial()
	dialer := &net.Dialer{}
	socket := "/tmp/.X11-unix/X" + display[1]
	conn, err := dialer.DialContext(dialCtx, "unix", "@"+socket)
	if err != nil {
		conn, err = dialer.DialContext(dialCtx, "unix", socket)
	}
	if err != nil {
		return nil, err
	}
	// 2. 用这组环境的 cookie 完成 X11 握手，不改进程环境。
	authority := env["XAUTHORITY"]
	if authority == "" {
		home, _ := os.UserHomeDir()
		authority = filepath.Join(home, ".Xauthority")
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	if at, ok := ctx.Deadline(); ok && at.Before(deadline) {
		deadline = at
	}
	_ = conn.SetDeadline(deadline)
	cookie := readXCookie(authority, display[1])
	var x *xgb.Conn
	if len(cookie) == 0 {
		x, err = xgb.NewConnNet(conn)
	} else {
		x, err = xgb.NewConnNetWithCookieHex(conn, hex.EncodeToString(cookie))
	}
	if err != nil {
		conn.Close()
	}
	return x, err
}

// readXCookie 读取 Xauthority 里匹配本机显示的 MIT cookie。
func readXCookie(path, display string) []byte {
	data, _ := os.ReadFile(path)
	host, _ := os.Hostname()
	for len(data) >= 2 {
		family := binary.BigEndian.Uint16(data)
		data = data[2:]
		var fields [4][]byte
		for i := range fields {
			field, rest, ok := readXAuthorityField(data)
			if !ok {
				return nil
			}
			fields[i], data = field, rest
		}
		if !(family == 65535 || family == 256 && string(fields[0]) == host) {
			continue
		}
		if (len(fields[1]) == 0 || string(fields[1]) == display) && bytes.Equal(fields[2], []byte("MIT-MAGIC-COOKIE-1")) && len(fields[3]) == 16 {
			return fields[3]
		}
	}
	return nil
}

func readXAuthorityField(data []byte) ([]byte, []byte, bool) {
	if len(data) < 2 {
		return nil, nil, false
	}
	n := int(binary.BigEndian.Uint16(data))
	if len(data) < 2+n {
		return nil, nil, false
	}
	return data[2 : 2+n], data[2+n:], true
}
