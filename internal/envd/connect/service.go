package connect

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const envdSystemdMarker = "# Managed by openvaala envd connect\n"

// envdSystemdUnit 根据配置文件生成用户服务的文件名和内容。
func envdSystemdUnit(configPath, defaultPath, executable string) (name, content string) {
	// 1. 默认配置使用短名；额外配置各自持有一个服务。
	name = "openvaala-envd.service"
	if filepath.Clean(configPath) != filepath.Clean(defaultPath) {
		fingerprint := sha256.Sum256([]byte(configPath))
		name = fmt.Sprintf("openvaala-envd-%x.service", fingerprint[:8])
	}
	// 2. ExecStart 只引用本机文件，不把连接链接写进 unit。
	quote := func(value string) string {
		return strconv.Quote(strings.NewReplacer("$", "$$", "%", "%%").Replace(value))
	}
	content = envdSystemdMarker + "[Unit]\nDescription=OpenVaala connected machine\n\n[Service]\nExecStart=" + quote(executable) +
		" envd connect --envd-config " + quote(configPath) + "\nRestart=on-failure\nRestartSec=5s\n\n[Install]\nWantedBy=default.target\n"
	return name, content
}

// installEnvdService 写入并启动当前用户的 envd 服务。
func installEnvdService(ctx context.Context, configPath, defaultPath string, stderr io.Writer) error {
	if runtime.GOOS != "linux" {
		return errors.New("envd systemd services are only supported on Linux")
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	name, content := envdSystemdUnit(configPath, defaultPath, executable)
	dir := filepath.Join(configDir, "systemd", "user")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	if _, err := inspectEnvdUnit(path); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		return err
	}
	if err := runSystemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if err := runSystemctl(ctx, "enable", name); err != nil {
		return err
	}
	if err := runSystemctl(ctx, "restart", name); err != nil {
		return err
	}
	// 3. 允许未登录时启动；系统拒绝修改时保留已安装的服务。
	if err := exec.CommandContext(ctx, "loginctl", "enable-linger", strconv.Itoa(os.Getuid())).Run(); err != nil {
		fmt.Fprintf(stderr, "The service was installed, but starting before login requires: sudo loginctl enable-linger %d\n", os.Getuid())
	}
	return nil
}

// uninstallEnvdService 停止并删除与指定配置对应的用户服务，保留配置。
func uninstallEnvdService(ctx context.Context, configPath, defaultPath string) error {
	if runtime.GOOS != "linux" {
		return errors.New("envd systemd services are only supported on Linux")
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	name, _ := envdSystemdUnit(configPath, defaultPath, "")
	path := filepath.Join(configDir, "systemd", "user", name)
	if exists, err := inspectEnvdUnit(path); err != nil || !exists {
		return err
	}
	if err := runSystemctl(ctx, "disable", "--now", name); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return runSystemctl(ctx, "daemon-reload")
}

// inspectEnvdUnit 区分未安装的服务和不由本命令管理的同名文件。
func inspectEnvdUnit(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode().IsRegular() {
		data, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		if strings.HasPrefix(string(data), envdSystemdMarker) {
			return true, nil
		}
	}
	return false, fmt.Errorf("refusing to modify a service not managed by openvaala envd connect: %s", path)
}

func runSystemctl(ctx context.Context, args ...string) error {
	output, err := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err == nil {
		return nil
	}
	return fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
}
