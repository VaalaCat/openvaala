//go:build !ios && !android

package app

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/cli"
)

func isMobilePlatform() bool { return false }

// acquirePlatformInstanceLock 取得桌面进程的单实例锁，再迁移旧登录项。
func acquirePlatformInstanceLock() bool {
	// 1. 只有打包的 Linux 正式版主实例迁移登录项。
	if !mygo.App.RequestSingleInstanceLock() {
		return false
	}
	if runtime.GOOS == "linux" && !mygo.IsDev() && mygo.App.IsPackaged() {
		configDir := os.Getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(configDir) {
			home, err := os.UserHomeDir()
			if err != nil {
				log.Printf("OpenVaala: read home for login entry: %v", err)
				return true
			}
			configDir = filepath.Join(home, ".config")
		}
		executable, err := os.Executable()
		if err != nil {
			log.Printf("OpenVaala: locate executable for login entry: %v", err)
			return true
		}
		if err := migrateLinuxLoginEntry(filepath.Join(configDir, "autostart"), executable); err != nil {
			log.Printf("OpenVaala: migrate login entry: %v", err)
		}
	}
	return true
}

// migrateLinuxLoginEntry 迁移旧版的登录项，保留已有的新登录项。
func migrateLinuxLoginEntry(directory, executable string) error {
	const oldIdentifier = "cloud.vaala.openvaala.desktop"
	const newIdentifier = "cat.vaala.openvaala.desktop"
	oldPath := filepath.Join(directory, oldIdentifier+".desktop")
	newPath := filepath.Join(directory, newIdentifier+".desktop")

	// 1. 已有新登录项时只删旧文件。
	if _, err := os.Lstat(newPath); err == nil {
		if err := os.Remove(oldPath); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// 2. 更新可执行文件路径和标识，保留登录参数以外的设置。
	data, err := os.ReadFile(oldPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), oldIdentifier, newIdentifier), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "Exec=") {
			quotedPath := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", "$", `\\$`, "%", "%%").Replace(executable)
			lines[i] = `Exec="` + quotedPath + `" --mygo-opened-at-login`
			break
		}
	}
	// 3. 先写好新登录项，再移除旧文件。
	file, err := os.CreateTemp(directory, ".openvaala-login-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(strings.Join(lines, "\n"))
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), newPath); err != nil {
		return err
	}
	return os.Remove(oldPath)
}

func (d *Desktop) configurePlatformWindow(o *mygo.WindowOptions) {
	o.Width, o.Height = d.preferences.Width, d.preferences.Height
	o.MinWidth, o.MinHeight = desktopMinSize, desktopMinSize
	d.windowPinSupported = platformSupportsWindowPin()
	o.AlwaysOnTop = d.windowPinSupported && d.preferences.WindowPinned
	kit.ConfigureWorkspaceTitleBar(o)
}
func (d *Desktop) startLocalRuntime(ctx context.Context) (runtimeEndpoint, error) {
	opt := d.opt.RuntimeServerStart
	conn, err := cli.EnsureRuntimeServer(ctx, &cli.RuntimeServerStartOpt{Config: opt.Config, Executable: opt.Executable, ConfigFlags: opt.ConfigFlags})
	return runtimeEndpoint{URL: conn.URL, Token: conn.Token, ServerID: conn.ServerID}, err
}
func (d *Desktop) registerPlatformLifecycle(w *mygo.Window) {
	w.OnResize(func() {
		width, height := w.Size()
		if width > 0 && height > 0 {
			d.preferences.Width, d.preferences.Height = max(desktopMinSize, width), max(desktopMinSize, height)
		}
	})
	mygo.App.OnSecondInstance(func(_ []string, _ string) { w.Restore(); w.Show(); w.Focus() })
}
