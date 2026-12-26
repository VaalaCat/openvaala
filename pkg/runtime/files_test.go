package runtime_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// TestSessionFiles 在两个真实目录和一个已结束的外部会话里列读、比较和保存文件。
func TestSessionFiles(t *testing.T) {
	ctx := t.Context()
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	a, b := newLocalExecutor(t, "one"), newLocalExecutor(t, "two")
	h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, a, b))
	conv := h.create(t)
	h.completeRound(t, conv, "保存对话", 2)
	outside := t.TempDir()
	child := defs.NewSessionID()
	if err := store.mutation.SetSession(ctx, defs.Session{ID: child, ConversationID: conv.ID, ParentSessionID: conv.RootSessionID, ParentTurnID: defs.NewTurnID(), ParentCallID: "spawn", AgentName: "already-stopped", External: &defs.ExternalSession{ExecutorID: "two", Cwd: outside}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, requested, dir, text string
		sid                      defs.SessionID
		readOnly                 bool
	}{{"one", "", a.GetDefinition().WorkspaceDirectory, "one\r\n", conv.RootSessionID, false}, {"two", "two", b.GetDefinition().WorkspaceDirectory, "two\n", conv.RootSessionID, false}, {"two", "", outside, "external", child, true}} {
		t.Run(tc.text, func(t *testing.T) {
			name := filepath.Join(tc.dir, "same")
			if err := os.WriteFile(name, []byte(tc.text), 0750); err != nil {
				t.Fatal(err)
			}
			loc := defs.FileLocation{ConversationID: conv.ID, SessionID: tc.sid, ExecutorID: tc.requested}
			list, err := h.rt.ListFiles(ctx, &runtime.ListFilesParams{Location: loc})
			if err != nil || list.ExecutorID != tc.id || list.Cwd != tc.dir || len(list.Entries) != 1 || list.Entries[0].Name != "same" {
				t.Fatalf("list=%+v err=%v", list, err)
			}
			loc.Path = "same"
			p := runtime.ReadFileParams{Location: loc}
			got, err := h.rt.ReadFile(ctx, &p)
			if err != nil || got.Content != tc.text || got.ReadOnly != tc.readOnly || got.Cwd != tc.dir || got.ExecutorID != tc.id || got.Revision != fmt.Sprintf("%x", sha256.Sum256([]byte(tc.text))) {
				t.Fatalf("read=%+v err=%v", got, err)
			}
			w := runtime.WriteFileParams{Location: loc, Content: "new", BaseRevision: got.Revision}
			if tc.readOnly {
				if _, err := h.rt.WriteFile(ctx, &w); !errors.Is(err, workspace.ErrOutsideWorkspace) {
					t.Fatalf("write outside: %v", err)
				}
				return
			}
			saved, err := h.rt.WriteFile(ctx, &w)
			if err != nil || saved.Revision == got.Revision {
				t.Fatalf("save=%+v %v", saved, err)
			}
			if _, err = h.rt.WriteFile(ctx, &w); !errors.Is(err, runtime.ErrFileChanged) {
				t.Fatalf("stale write=%v", err)
			}
			if f, err := os.Stat(name); err != nil || (goruntime.GOOS != "windows" && f.Mode().Perm() != 0750) {
				t.Fatalf("mode: %v %v", f, err)
			}
			for _, disk := range []string{"\x00binary", ""} {
				if disk == "" {
					err = os.Remove(name)
				} else {
					err = os.WriteFile(name, []byte(disk), 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
				w.BaseRevision = saved.Revision
				if _, err = h.rt.WriteFile(ctx, &w); !errors.Is(err, runtime.ErrFileChanged) {
					t.Fatalf("changed disk %q: %v", disk, err)
				}
				w.BaseRevision = runtime.MissingFileRevision
				if disk != "" {
					bin, err := h.rt.ReadFile(ctx, &p)
					if err != nil || !bin.IsBinary || bin.Content != "" {
						t.Fatalf("binary=%+v %v", bin, err)
					}
					w.BaseRevision = bin.Revision
				}
				if _, err = h.rt.WriteFile(ctx, &w); err != nil {
					t.Fatalf("explicit overwrite: %v", err)
				}
			}
			for _, size := range []int{0, 4 << 20, 4<<20 + 1} {
				if err = os.WriteFile(name, []byte(strings.Repeat("x", size)), 0600); err != nil {
					t.Fatal(err)
				}
				f, err := h.rt.ReadFile(ctx, &p)
				if err != nil || f.TooLarge != (size > 4<<20) || (!f.TooLarge && len(f.Content) != size) || (f.TooLarge && f.Content != "") {
					t.Fatalf("size=%d tooLarge=%v len=%d err=%v", size, f.TooLarge, len(f.Content), err)
				}
			}
			for _, path := range []string{"", "../outside"} {
				p.Location.Path = path
				if _, err = h.rt.ReadFile(ctx, &p); err == nil {
					t.Fatalf("unexpectedly read %q", path)
				}
			}
			// 绝对路径读取保留所选 Executor 和大小上限，不可用于 HEAD 或写入。
			abs := filepath.Join(t.TempDir(), "absolute.png")
			png := "\x89PNG\r\n\x1a\n"
			if err := os.WriteFile(abs, []byte(png), 0600); err != nil {
				t.Fatal(err)
			}
			p.Location.Path = abs
			image, err := h.rt.ReadFile(ctx, &p)
			if err != nil || image.Image == nil || string(image.Image.Data) != png || !image.ReadOnly || image.ExecutorID != tc.id {
				t.Fatalf("absolute image = %+v, %v", image, err)
			}
			p.Ref = "HEAD"
			if _, err := h.rt.ReadFile(ctx, &p); err == nil {
				t.Fatal("absolute path unexpectedly accepted for HEAD")
			}
			w.Location.Path, w.BaseRevision = abs, image.Revision
			if _, err := h.rt.WriteFile(ctx, &w); err == nil {
				t.Fatal("absolute path unexpectedly accepted for write")
			}
		})
	}
	// 冷读外部 Session：停掉原 Runtime 后只留下已保存的对话记录，重启不打开 Conversation。
	h.stop(t)
	cold := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, a, b))
	f, err := cold.rt.ReadFile(ctx, &runtime.ReadFileParams{Location: defs.FileLocation{ConversationID: conv.ID, SessionID: child, Path: "same"}})
	if err != nil || f.Content != "external" || !f.ReadOnly {
		t.Fatalf("cold external read = %+v %v", f, err)
	}
	opened, err := cold.rt.IsConversationOpen(ctx, &runtime.GetConversationRequest{ConversationID: conv.ID})
	if err != nil || opened {
		t.Fatalf("file read opened conversation: %v %v", opened, err)
	}

}

func TestSessionFileLocationUsesTargetRules(t *testing.T) {
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	local := newLocalExecutor(t, "local")
	remote := executor.NewSSHExecutor(executor.NewSSHExecutorOpt(&defs.ExecutorDefinition{
		ID:                 "ssh",
		Kind:               defs.ExecutorKindSSH,
		WorkspaceDirectory: "/srv/project",
	}, "test@127.0.0.1:1", filepath.Join(t.TempDir(), "missing-key")))
	h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, local, remote))
	conv := h.create(t)
	for _, tc := range []struct {
		name, executorID, path, ref, wantError string
	}{
		{"local relative escape", "local", filepath.Join("..", "file"), "", "invalid session file location"},
		{"local absolute HEAD", "local", filepath.Join(local.GetDefinition().WorkspaceDirectory, "file"), "HEAD", "invalid session file location"},
		{"ssh relative escape", "ssh", "nested/../../file", "", "invalid session file location"},
		{"ssh absolute HEAD", "ssh", "/srv/project/note", "HEAD", "invalid session file location"},
		{"ssh absolute disk read", "ssh", "/srv/project/note", "", "missing-key"},
		{"ssh literal backslashes", "ssh", `..\file`, "", "missing-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.rt.ReadFile(t.Context(), &runtime.ReadFileParams{
				Location: defs.FileLocation{
					ConversationID: conv.ID,
					SessionID:      conv.RootSessionID,
					ExecutorID:     tc.executorID,
					Path:           tc.path,
				},
				Ref: tc.ref,
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error=%v, want %q", err, tc.wantError)
			}
		})
	}
}

// TestListFilesExclusions 核对文件面板只过滤默认排除项，同名文件仍能通过路径读取。
func TestFileImageContents(t *testing.T) {
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	local := newLocalExecutor(t, "one")
	h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, local))
	conv := h.create(t)
	for _, tc := range []struct{ name, content, mime string }{{"png", "\x89PNG\r\n\x1a\n", "image/png"}, {"jpeg", "\xff\xd8\xff", "image/jpeg"}, {"gif", "GIF89a", "image/gif"}, {"webp", "RIFF0000WEBPVP8 ", "image/webp"}, {"svg", "<svg/>", ""}, {"binary", "\x00", ""}, {"large", "GIF89a" + strings.Repeat("x", 4<<20), ""}} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(local.GetDefinition().WorkspaceDirectory, tc.name), []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			r, err := h.rt.ReadFile(t.Context(), &runtime.ReadFileParams{Location: defs.FileLocation{ConversationID: conv.ID, SessionID: conv.RootSessionID, Path: tc.name}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.mime != "" {
				if r.Image == nil || r.Image.MIME != tc.mime || string(r.Image.Data) != tc.content || !r.IsBinary {
					t.Fatal("missing image")
				}
			} else if r.Image != nil || tc.name == "large" && !r.TooLarge || tc.name == "binary" && !r.IsBinary || tc.name == "svg" && r.Content != tc.content {
				t.Fatal("wrong classification")
			}
		})
	}
}

func TestListFilesExclusions(t *testing.T) {
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	local := newLocalExecutor(t, "local")
	h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, local))
	conv := h.create(t)
	for _, tc := range []struct {
		dir            string
		folders, files []string
		want           []runtime.FileEntry
	}{
		{"", []string{".git", ".svn", ".hg", ".jj", ".sl", ".repo", "CVS", ".settings", "nested"}, []string{".DS_Store", "Thumbs.db", ".classpath", ".gitignore"}, []runtime.FileEntry{{Name: ".gitignore"}, {Name: "nested", IsDirectory: true}}},
		{"nested", []string{".github"}, []string{".git", ".env", "notes.md"}, []runtime.FileEntry{{Name: ".env"}, {Name: ".github", IsDirectory: true}, {Name: "notes.md"}}},
	} {
		dir := filepath.Join(local.GetDefinition().WorkspaceDirectory, tc.dir)
		for _, name := range tc.folders {
			if err := os.Mkdir(filepath.Join(dir, name), 0755); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range tc.files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		loc := defs.FileLocation{ConversationID: conv.ID, SessionID: conv.RootSessionID, Path: tc.dir}
		got, err := h.rt.ListFiles(t.Context(), &runtime.ListFilesParams{Location: loc})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Entries, tc.want) {
			t.Errorf("file/list(%q) = %+v, want %+v", tc.dir, got.Entries, tc.want)
		}
		loc.Path = filepath.Join(tc.dir, tc.files[0])
		read, err := h.rt.ReadFile(t.Context(), &runtime.ReadFileParams{Location: loc})
		if err != nil || read.Content != "data" {
			t.Fatalf("file/read(%q) = %+v, %v", loc.Path, read, err)
		}
	}
}
