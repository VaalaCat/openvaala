package workspace_test

import (
	"cmp"
	"errors"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/workspace"
)

func TestNewSSHWorkspace(t *testing.T) {
	// 1. 逐项构造带用户、端口、IPv6 及无效地址的工作区。
	for _, tt := range []struct {
		name     string
		root     string
		address  string
		wantErr  bool
		wantRoot string
	}{
		{
			name:    "user_host_port",
			root:    "/srv/project",
			address: "me@devbox:2222",
		},
		{
			name:    "host_only",
			root:    "/srv/project",
			address: "devbox",
		},
		{
			name:    "ipv6_with_port",
			root:    "/srv/project",
			address: "me@[::1]:2222",
		},
		{
			name:     "clean_posix_root",
			root:     "/srv/project/../remote//.",
			address:  "me@devbox",
			wantRoot: "/srv/remote",
		},
		{
			name:    "reject_host_drive_root",
			root:    `C:\remote`,
			address: "me@devbox",
			wantErr: true,
		},
		{
			name:    "relative_root",
			root:    "project",
			address: "me@devbox",
			wantErr: true,
		},
		{
			name:    "empty_host",
			root:    "/srv/project",
			address: "me@",
			wantErr: true,
		},
		{
			name:    "empty_address",
			root:    "/srv/project",
			address: "",
			wantErr: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			instance, err := workspace.NewSSHWorkspace(workspace.NewSSHWorkspaceOpt(tt.root, tt.address, ""))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && instance.GetRootDirectory() != cmp.Or(tt.wantRoot, tt.root) {
				t.Fatalf("root = %q", instance.GetRootDirectory())
			}
		})
	}
}

func TestSSHWritesRejectPathsOutsidePOSIXRoot(t *testing.T) {
	ws, err := workspace.NewSSHWorkspace(workspace.NewSSHWorkspaceOpt("/srv/project", "me@devbox", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	for _, target := range []string{"/srv/project-other/file", "/srv/project/../outside", "file", `C:\srv\project\file`} {
		t.Run(target, func(t *testing.T) {
			if err := ws.WriteFile(t.Context(), target, nil, 0600, false); !errors.Is(err, workspace.ErrOutsideWorkspace) {
				t.Fatalf("WriteFile(%q): %v", target, err)
			}
		})
	}
}
