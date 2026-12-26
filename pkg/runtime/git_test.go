package runtime_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// TestSessionGit 比较子目录中的 HEAD 和磁盘，忽略两者之间的暂存内容。
func TestSessionGit(t *testing.T) {
	ctx := t.Context()
	store, model := openRuntimeStore(t), newRuntimeModel(t)
	other, repo := newLocalExecutor(t, "other"), newLocalExecutor(t, "repo")
	root := repo.GetDefinition().WorkspaceDirectory
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	h := startTestRuntimeWithOpt(t, store, model, newExecutorRuntimeOpt(store, model, other, repo))
	conv, err := h.rt.CreateConversation(ctx, &runtime.CreateConversationRequest{AgentName: "assistant", ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"repo": sub}}})
	if err != nil {
		t.Fatal(err)
	}
	loc := defs.FileLocation{ConversationID: conv.ID, SessionID: conv.RootSessionID, ExecutorID: "repo"}
	status := func() *runtime.GitStatusResult {
		t.Helper()
		got, err := h.rt.GetGitStatus(ctx, &runtime.GitStatusParams{Location: loc})
		if err != nil {
			t.Fatal(err)
		}
		if got.ExecutorID != "repo" || got.Cwd != sub {
			t.Fatalf("status location: %+v", got)
		}
		return got
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v %v %s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if got := status(); got.IsRepository {
		t.Fatalf("non-repository: %+v", got)
	}
	git("init", "-b", "main")
	git("config", "core.autocrlf", "false")
	write("sub/a", "new")
	git("add", "sub/a")
	if got := status(); !got.IsRepository || got.Branch != "main" || !reflect.DeepEqual(got.Files, []runtime.GitFileChange{{Kind: "added", Path: "a"}}) {
		t.Fatalf("unborn: %+v", got)
	}
	for _, path := range []string{"d", "m", "r", "restored", "uncached", "moved"} {
		write("sub/"+path, path+"\n")
	}
	git("add", ".")
	git("-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "-m", "base")
	git("rm", "sub/d")
	git("mv", "sub/r", "sub/r new")
	write("sub/m", "staged")
	write("sub/restored", "staged")
	write("sub/new", "new")
	git("add", ".")
	write("sub/restored", "restored\n")
	write("sub/m", "disk\n")
	git("rm", "--cached", "sub/uncached")
	untracked := "-untracked\nname"
	if goruntime.GOOS == "windows" {
		untracked = "-untracked name"
	}
	write("sub/"+untracked, "untracked")
	write("outside", "outside")
	if err := os.Rename(filepath.Join(sub, "moved"), filepath.Join(sub, "moved on disk")); err != nil {
		t.Fatal(err)
	}
	index := func() []byte {
		data, err := os.ReadFile(filepath.Join(root, ".git/index"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := index()
	want := []runtime.GitFileChange{{Path: untracked, Kind: "untracked"}, {Path: "d", Kind: "deleted"}, {Path: "m", Kind: "modified"}, {Path: "moved", Kind: "deleted"}, {Path: "moved on disk", Kind: "untracked"}, {Path: "new", Kind: "added"}, {Path: "r new", OldPath: "r", Kind: "renamed"}}
	if got := status(); !reflect.DeepEqual(got.Files, want) {
		t.Fatalf("status=%+v want=%+v", got.Files, want)
	}
	if !bytes.Equal(before, index()) {
		t.Fatal("status changed the index")
	}
	for _, tc := range []struct{ path, ref, text string }{{"r", "HEAD", "r\n"}, {"m", "HEAD", "m\n"}, {"m", "", "disk\n"}, {"r new", "", "r\n"}} {
		loc.Path = tc.path
		f, err := h.rt.ReadFile(ctx, &runtime.ReadFileParams{Location: loc, Ref: tc.ref})
		if err != nil || f.Content != tc.text || f.Cwd != sub || f.ExecutorID != "repo" || f.ReadOnly != (tc.ref == "HEAD") {
			t.Fatalf("read %v = %+v %v", tc, f, err)
		}
	}
}
