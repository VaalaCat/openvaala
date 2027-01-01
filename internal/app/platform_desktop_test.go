//go:build !ios && !android

package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMigrateLinuxLoginEntry 检查升级保留系统登录项状态和新文件。
func TestMigrateLinuxLoginEntry(t *testing.T) {
	const oldIdentifier = "cloud.vaala.openvaala.desktop"
	const newIdentifier = "cat.vaala.openvaala.desktop"
	const enabled = "[Desktop Entry]\nExec=\"/opt/OpenVaala\" --mygo-opened-at-login\nX-GNOME-Autostart-enabled=true\n"
	const disabled = "[Desktop Entry]\nX-Example=" + oldIdentifier + "\nHidden=true\n"
	const migratedDisabled = "[Desktop Entry]\nX-Example=" + newIdentifier + "\nHidden=true\n"
	for _, tc := range []struct{ name, executable, oldEntry, newEntry, want string }{
		{name: "无旧条目，不新建"},
		{name: "继续启用", oldEntry: enabled, want: enabled},
		{
			name:       "从 tar.gz 安装换到新路径",
			executable: `/opt/OpenVaala 100%/openvaala`,
			oldEntry:   "[Desktop Entry]\nExec=\"/home/user/.local/openvaala.app/openvaala\" --mygo-opened-at-login\nHidden=true\n",
			want:       "[Desktop Entry]\nExec=\"/opt/OpenVaala 100%%/openvaala\" --mygo-opened-at-login\nHidden=true\n",
		},
		{name: "继续停用并更新标识", oldEntry: disabled, want: migratedDisabled},
		{name: "已有新条目，只删旧的", oldEntry: enabled, newEntry: migratedDisabled, want: migratedDisabled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			executable := tc.executable
			if executable == "" {
				executable = "/opt/OpenVaala"
			}
			oldPath := filepath.Join(directory, oldIdentifier+".desktop")
			newPath := filepath.Join(directory, newIdentifier+".desktop")
			if tc.oldEntry != "" {
				require.NoError(t, os.WriteFile(oldPath, []byte(tc.oldEntry), 0o644))
			}
			if tc.newEntry != "" {
				require.NoError(t, os.WriteFile(newPath, []byte(tc.newEntry), 0o644))
			}
			for range 2 {
				require.NoError(t, migrateLinuxLoginEntry(directory, executable))
				require.NoFileExists(t, oldPath)
				if tc.want == "" {
					require.NoFileExists(t, newPath)
				} else {
					data, err := os.ReadFile(newPath)
					require.NoError(t, err)
					require.Equal(t, tc.want, string(data))
				}
			}
		})
	}
}
