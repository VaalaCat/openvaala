package runtime

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

const maxFileBytes = 4 << 20

// sessionFile 是一次文件调用借到的工作区及解析后的会话位置。
type sessionFile struct {
	work                  workspace.Workspace
	executorID, cwd, path string
	readOnly              bool
}

// borrowSessionFile 读取来源会话记录，按实际执行位置借用其对话工作区。
func (r *runtimeImpl) borrowSessionFile(ctx context.Context, loc defs.FileLocation, allowAbsolute bool) (sessionFile, context.Context, func(), error) {
	var file sessionFile
	absolute := filepath.IsAbs(loc.Path)
	if loc.ConversationID == "" || loc.SessionID == "" || (loc.Path != "" && !filepath.IsLocal(loc.Path) && !(allowAbsolute && absolute)) || strings.IndexByte(loc.Path, 0) >= 0 {
		return file, nil, nil, errors.New("invalid session file location")
	}
	record, err := r.GetSession(ctx, loc.ConversationID, loc.SessionID)
	if err != nil {
		return file, nil, nil, err
	}
	// 1. 显式 Executor 优先于会话绑定和对话默认值。
	id := loc.ExecutorID
	if record.External != nil {
		id = cmp.Or(id, record.External.ExecutorID)
	}
	var defaultID string
	var ws workspace.Workspace
	var release func()
	running, err := r.getRunningConversation(ctx, loc.ConversationID)
	switch {
	case err == nil:
		if id == "" || (record.External != nil && record.External.ExecutorID == "") {
			_, defaultID = running.conversation.GetExecutorDetails()
			id = cmp.Or(id, defaultID)
		}
		ws, ctx, release, err = running.conversation.BorrowExecutorWorkspace(ctx, id, false)
	case errors.Is(err, ErrConversationNotOpen):
		// 2. 冷读使用已保存的执行位置，不通过 OpenConversation 恢复根 Agent。
		saved, getErr := r.GetConversation(ctx, &GetConversationRequest{ConversationID: loc.ConversationID})
		if getErr != nil {
			return file, nil, nil, getErr
		}
		executors, getErr := r.definitions.Load().conversationDefinitions.Executors.GetExecutors(ctx, saved.ID)
		if getErr != nil {
			return file, nil, nil, getErr
		}
		ws, id, defaultID, err = conversation.OpenStoredFileWorkspace(ctx, saved.ExecutorSettings, executors, id)
		if err == nil {
			release = func() { _ = ws.Close() }
		}
	}
	if err != nil {
		return file, nil, nil, err
	}
	// 3. 只在同一 Executor 上使用外部会话的工作目录。
	cwd := ws.GetRootDirectory()
	if ext := record.External; ext != nil && cmp.Or(ext.ExecutorID, defaultID) == id && ext.Cwd != "" {
		if filepath.IsAbs(ext.Cwd) {
			cwd = filepath.Clean(ext.Cwd)
		} else {
			cwd = filepath.Join(cwd, ext.Cwd)
		}
	}
	rel, err := filepath.Rel(ws.GetRootDirectory(), cwd)
	file = sessionFile{work: ws, executorID: id, cwd: cwd, readOnly: absolute || err != nil || !filepath.IsLocal(rel)}
	if absolute {
		file.path = filepath.Clean(loc.Path)
	} else {
		file.path = filepath.Join(cwd, loc.Path)
	}
	return file, ctx, release, nil
}

// ListFiles 列出目标目录的直接子项。
func (r *runtimeImpl) ListFiles(ctx context.Context, p *ListFilesParams) (*ListFilesResult, error) {
	file, ctx, release, err := r.borrowSessionFile(ctx, p.Location, false)
	if err != nil {
		return nil, err
	}
	defer release()
	entries, err := file.work.ReadDirectory(ctx, file.path)
	if err != nil {
		return nil, err
	}
	result := &ListFilesResult{ExecutorID: file.executorID, Cwd: file.cwd, Entries: make([]FileEntry, 0, len(entries))}
	for _, e := range entries {
		// 文件面板按 Zed 的默认 file_scan_exclusions 跳过这些名称。
		switch e.Name {
		case ".git", ".svn", ".hg", ".jj", ".sl", ".repo", "CVS", ".DS_Store", "Thumbs.db", ".classpath", ".settings":
			continue
		}
		isDir := e.IsDirectory
		if !isDir && !e.IsFile {
			meta, err := file.work.GetMetadata(ctx, filepath.Join(file.path, e.Name), true)
			if err != nil || (!meta.IsDirectory && !meta.IsFile) {
				continue
			}
			isDir = meta.IsDirectory
		}
		result.Entries = append(result.Entries, FileEntry{Name: e.Name, IsDirectory: isDir})
	}
	return result, nil
}

// ReadFile 读取指定版本的文件并返回可编辑文本或显示限制。
func (r *runtimeImpl) ReadFile(ctx context.Context, p *ReadFileParams) (*ReadFileResult, error) {
	if (p.Ref != "" && p.Ref != "HEAD") || filepath.Clean(p.Location.Path) == "." {
		return nil, errors.New("invalid file path or ref")
	}
	file, ctx, release, err := r.borrowSessionFile(ctx, p.Location, p.Ref == "")
	if err != nil {
		return nil, err
	}
	defer release()
	if p.Ref == "HEAD" {
		return file.readHeadFile(ctx, p.Location.Path)
	}
	content, err := file.work.ReadFile(ctx, file.path, 0, maxFileBytes+1)
	if err != nil {
		return nil, err
	}
	return file.readResult(content.Content, content.Size), nil
}

// readResult 按字节数和编码区分可编辑文本、二进制和过大的文件。
func (f sessionFile) readResult(data []byte, size int64) *ReadFileResult {
	result := &ReadFileResult{ExecutorID: f.executorID, Cwd: f.cwd, ReadOnly: f.readOnly}
	if size > maxFileBytes || len(data) > maxFileBytes {
		result.TooLarge = true
		return result
	}
	result.Revision = fmt.Sprintf("%x", sha256.Sum256(data))
	switch mime := http.DetectContentType(data); mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		result.Image = &FileImage{MIME: mime, Data: data}
		result.IsBinary = true
		return result
	}
	result.IsBinary = !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0
	if !result.IsBinary {
		result.Content = string(data)
	}
	return result
}

// WriteFile 比较保存基线，通过受工作区根目录限制的接口写入。
func (r *runtimeImpl) WriteFile(ctx context.Context, p *WriteFileParams) (*WriteFileResult, error) {
	if filepath.Clean(p.Location.Path) == "." || p.BaseRevision == "" || len(p.Content) > maxFileBytes || !utf8.ValidString(p.Content) || strings.IndexByte(p.Content, 0) >= 0 {
		return nil, errors.New("saving requires a file path, base revision and up to 4 MiB of UTF-8 text")
	}
	file, ctx, release, err := r.borrowSessionFile(ctx, p.Location, false)
	if err != nil {
		return nil, err
	}
	defer release()
	if file.readOnly {
		return nil, workspace.ErrOutsideWorkspace
	}
	revision := MissingFileRevision
	mode := fs.FileMode(0644)
	meta, err := file.work.GetMetadata(ctx, file.path, true)
	switch {
	case err == nil:
		if !meta.IsFile {
			return nil, workspace.ErrNotRegularFile
		}
		mode = meta.Mode
		disk, err := file.work.ReadFile(ctx, file.path, 0, maxFileBytes+1)
		if err != nil {
			return nil, err
		}
		if disk.Size > maxFileBytes || len(disk.Content) > maxFileBytes {
			return nil, ErrFileChanged
		}
		revision = fmt.Sprintf("%x", sha256.Sum256(disk.Content))
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	if p.BaseRevision != revision {
		return nil, ErrFileChanged
	}
	data := []byte(p.Content)
	if err = file.work.WriteFile(ctx, file.path, data, mode, revision == MissingFileRevision); err != nil {
		return nil, err
	}
	return &WriteFileResult{Revision: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
}
