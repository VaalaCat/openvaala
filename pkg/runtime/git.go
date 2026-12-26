package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// gitOutput 收到超出上限的输出后继续排空管道，不把超出的字节留在内存中。
type gitOutput struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (w *gitOutput) Write(p []byte) (int, error) {
	n := min(len(p), w.limit-w.buffer.Len())
	w.buffer.Write(p[:n])
	w.truncated = w.truncated || n < len(p)
	return len(p), nil
}

type gitExitError struct {
	code    int
	message string
}

func (e *gitExitError) Error() string {
	return fmt.Sprintf("git exited with code %d: %s", e.code, e.message)
}

// git 在借到的工作目录运行 Git，返回原始输出，取消请求时停止并等待进程。
func (f sessionFile) git(ctx context.Context, limit int, args ...string) (string, error) {
	// 1. 直接启动 Git，并为本次命令设置环境和输出上限。
	out, diagnostic := gitOutput{limit: limit}, gitOutput{limit: 4096}
	proc, err := f.work.StartProcess(ctx, &workspace.ProcessRequest{
		Directory: f.cwd,
		Program:   "git",
		Args:      append([]string{"--literal-pathspecs", "-c", "core.fsmonitor=false"}, args...),
		Env:       []string{"LC_ALL=C", "GIT_OPTIONAL_LOCKS=0"},
		Stdout:    &out,
		Stderr:    &diagnostic,
	})
	if err != nil {
		return "", err
	}
	code, err := waitRequestProcess(ctx, proc)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", &gitExitError{code, strings.TrimSpace(diagnostic.buffer.String())}
	}
	if out.truncated {
		return "", errors.New("git output exceeds size limit")
	}
	return out.buffer.String(), nil
}

// waitRequestProcess 等待 RPC 启动的一次性进程；请求取消时不等待离线机器确认停止。
func waitRequestProcess(ctx context.Context, process workspace.Process) (int, error) {
	// 1. 取消时终止本机或 SSH 进程；envd 将停止留在队列并释放本地流。
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopped)
		_ = workspace.CloseProcess(process)
	})
	code, err := process.Wait()
	if !stop() {
		<-stopped
	}
	return code, err
}

// readHeadFile 先读取 HEAD blob 的类型和大小，再取正文；不把目录当文件返回。
func (f sessionFile) readHeadFile(ctx context.Context, path string) (*ReadFileResult, error) {
	object := "HEAD:./" + pathForGit(f.work, path)
	kind, err := f.git(ctx, 32, "cat-file", "-t", object)
	if err != nil {
		return nil, err
	}
	if kind != "blob\n" {
		return nil, workspace.ErrNotRegularFile
	}
	sizeText, err := f.git(ctx, 64, "cat-file", "-s", object)
	if err != nil {
		return nil, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(sizeText), 10, 64)
	if err != nil {
		return nil, err
	}
	f.readOnly = true
	if size > maxFileBytes {
		return f.readResult(nil, size), nil
	}
	blob, err := f.git(ctx, maxFileBytes, "cat-file", "blob", object)
	if err != nil {
		return nil, err
	}
	return f.readResult([]byte(blob), int64(len(blob))), nil
}

// GetGitStatus 读取 HEAD 到磁盘的变化；另列未跟踪文件并核对索引中已删除的路径。
func (r *runtimeImpl) GetGitStatus(ctx context.Context, p *GitStatusParams) (*GitStatusResult, error) {
	if p.Location.Path != "" {
		return nil, errors.New("git/status requires an empty path")
	}
	file, ctx, release, err := r.borrowSessionFile(ctx, p.Location, false)
	if err != nil {
		return nil, err
	}
	defer release()
	// 1. 区分非仓库、未提交分支、游离 HEAD 和 Git 本身不可用。
	result := &GitStatusResult{ExecutorID: file.executorID, Cwd: file.cwd, Files: []GitFileChange{}}
	inside, err := file.git(ctx, 32, "rev-parse", "--is-inside-work-tree")
	var exit *gitExitError
	if errors.As(err, &exit) && exit.code == 128 && strings.HasPrefix(exit.message, "fatal: not a git repository") {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(inside) != "true" {
		return result, nil
	}
	result.IsRepository = true
	branch, err := file.git(ctx, 4096, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil && !(errors.As(err, &exit) && exit.code == 1) {
		return nil, err
	}
	result.Branch = strings.TrimSuffix(branch, "\n")
	base, err := file.git(ctx, 128, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		if !errors.As(err, &exit) || exit.code != 1 {
			return nil, err
		}
		base, err = file.git(ctx, 128, "hash-object", "-t", "tree", "--stdin")
		if err != nil {
			return nil, err
		}
	}
	// 2. --relative 和 . 将两条改名路径都限定在 Cwd；NUL 分隔保留文件名里的换行和空格。
	const listingLimit = 4 << 20
	raw, err := file.git(ctx, listingLimit, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--raw", "--no-abbrev", "--relative", "-M", "-z", strings.TrimSpace(base), "--", ".")
	if err != nil {
		return nil, err
	}
	others, err := file.git(ctx, listingLimit, "ls-files", "-z", "--others", "--exclude-standard", "--", ".")
	if err != nil {
		return nil, err
	}
	changes := map[string]GitFileChange{}
	for name := range strings.SplitSeq(others, "\x00") {
		if name != "" && !strings.HasSuffix(name, "/") {
			changes[name] = GitFileChange{Path: name, Kind: "untracked"}
		}
	}
	// 3. 暂存删除并不一定真的删除了磁盘文件：有同名普通文件时比较它与 HEAD 的 blob。
	for raw != "" {
		header, rest, ok := strings.Cut(raw, "\x00")
		fields := strings.Fields(header)
		name, rest, hasName := strings.Cut(rest, "\x00")
		if !ok || len(fields) != 5 || !hasName {
			return nil, errors.New("invalid git diff record")
		}
		raw = rest
		kind := fields[4][0]
		switch kind {
		case 'R', 'D':
			meta, statErr := file.work.GetMetadata(ctx, workspace.GetWorkspaceAbsolutePath(file.work, file.cwd, name), false)
			exists := statErr == nil && !meta.IsDirectory
			if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
				return nil, statErr
			}
			if exists {
				changes[name] = GitFileChange{Path: name, Kind: "modified"}
				if meta.IsFile {
					hash, err := file.git(ctx, 128, "hash-object", "--no-filters", "--", name)
					if err != nil {
						return nil, err
					}
					mode := "100644"
					if meta.Mode.Perm()&0100 != 0 {
						mode = "100755"
					}
					if strings.TrimSpace(hash) == fields[2] && fields[0] == ":"+mode {
						delete(changes, name)
					}
				}
			} else {
				changes[name] = GitFileChange{Path: name, Kind: "deleted"}
			}
			if kind == 'R' {
				target, rest, ok := strings.Cut(raw, "\x00")
				if !ok {
					return nil, errors.New("missing git rename target")
				}
				raw = rest
				if exists {
					changes[target] = GitFileChange{Path: target, Kind: "added"}
				} else {
					delete(changes, name)
					changes[target] = GitFileChange{Path: target, OldPath: name, Kind: "renamed"}
				}
			}
		case 'A':
			changes[name] = GitFileChange{Path: name, Kind: "added"}
		default:
			changes[name] = GitFileChange{Path: name, Kind: "modified"}
		}
	}
	for _, change := range changes {
		result.Files = append(result.Files, change)
	}
	slices.SortFunc(result.Files, func(a, b GitFileChange) int { return strings.Compare(a.Path, b.Path) })
	return result, nil
}
