package workspace

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
)

// localWorkspaceImpl 是本机目录上的工作区：读取直接访问本机文件系统，写入经 os.Root 限制在根目录内，命令在本机执行。
type localWorkspaceImpl struct {
	opt *LocalWorkspaceOpt
}

// LocalWorkspaceOpt 保存本机工作区的根目录和命令环境变量。
type LocalWorkspaceOpt struct {
	// RootDirectory 是工作区根目录，必须是绝对路径。
	RootDirectory string
	// Environment 是执行命令用的环境变量，格式同 os.Environ；为 nil 时继承当前进程的环境。
	Environment []string
	// DisableLocalExec 是否拒绝本机子进程和交互终端？
	DisableLocalExec bool
	Shell            string
	// AllowedDirectory 非空时是限制文件访问的配置目录。
	AllowedDirectory string
}

// NewLocalWorkspaceOpt 保存本机工作区根目录。
func NewLocalWorkspaceOpt(rootDirectory string) *LocalWorkspaceOpt {
	// 1. 创建根目录配置。
	return &LocalWorkspaceOpt{RootDirectory: rootDirectory}
}

// WithEnvironment 设置命令环境变量并返回本配置。
func (o *LocalWorkspaceOpt) WithEnvironment(environment []string) *LocalWorkspaceOpt {
	// 1. 保存环境变量列表。
	o.Environment = environment
	return o
}

// NewLocalWorkspace 校验并保存本机工作区配置。
func NewLocalWorkspace(opt *LocalWorkspaceOpt) (Workspace, error) {
	// 1. 要求根目录为绝对路径，清理路径后保存配置。
	if opt == nil || !filepath.IsAbs(opt.RootDirectory) {
		return nil, errors.New("local workspace requires an absolute root directory")
	}
	cfg := *opt
	cfg.RootDirectory = filepath.Clean(opt.RootDirectory)
	return &localWorkspaceImpl{opt: &cfg}, nil
}

// GetPathStyle 返回本机文件系统的路径写法。
func (*localWorkspaceImpl) GetPathStyle() defs.PathStyle {
	if os.PathSeparator == '\\' {
		return defs.PathStyleWindows
	}
	return defs.PathStylePOSIX
}

// GetRootDirectory 返回本机工作区根目录。
func (w *localWorkspaceImpl) GetRootDirectory() string {
	// 1. 读取配置中的根目录。
	return w.opt.RootDirectory
}

// GetHomeDirectory 返回本机当前用户的主目录。
func (w *localWorkspaceImpl) GetHomeDirectory(ctx context.Context) (string, error) {
	// 1. 先检查取消，再读取用户主目录。
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return os.UserHomeDir()
}

// ReadFile 按偏移读取本机普通文件的一页内容。
func (w *localWorkspaceImpl) ReadFile(ctx context.Context, path string, offset int64, limit int) (*FileContent, error) {
	// 1. 检查取消，打开文件并检查普通文件类型。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := w.openRead(path, os.O_RDONLY|localNonblock)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegularFile
	}
	// 2. 定位并读取一页，附带文件大小和 EOF。
	return readFileContent(file, info.Size(), offset, limit)
}

// WriteFile 在工作区内写入完整文件。
func (w *localWorkspaceImpl) WriteFile(ctx context.Context, path string, content []byte, mode fs.FileMode, createOnly bool) error {
	// 1. 检查取消，打开受限根目录并写入临时文件后提交。
	if err := ctx.Err(); err != nil {
		return err
	}
	root, relative, err := w.openRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return writeFileAtomically(root, relative, content, mode, createOnly)
}

// OpenFileReader 打开本机文件的读取端。
func (w *localWorkspaceImpl) OpenFileReader(ctx context.Context, path string) (io.ReadCloser, error) {
	// 1. 检查取消，展开路径并打开文件，路径可以位于工作区外。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := w.openRead(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	return file, nil
}

// CreateFileWriter 创建本机文件的写入端。
func (w *localWorkspaceImpl) CreateFileWriter(ctx context.Context, path string, mode fs.FileMode) (io.WriteCloser, error) {
	// 1. 检查取消，展开路径并创建父目录，再创建或覆盖目标文件。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.opt.AllowedDirectory != "" {
		root, target, err := w.openRoot(path)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		if err = root.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return nil, err
		}
		file, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode.Perm())
		if err != nil {
			return nil, err
		}
		if err = file.Chmod(mode.Perm()); err != nil {
			file.Close()
			return nil, err
		}
		return file, nil
	}
	target := getAbsolutePath(w.opt.RootDirectory, path)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode.Perm())
	if err != nil {
		return nil, err
	}
	// 2. 把文件权限设成 mode，不受 umask 影响。
	if err := file.Chmod(mode.Perm()); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// AppendFile 在工作区内续写文件并返回实际大小。
func (w *localWorkspaceImpl) AppendFile(ctx context.Context, path string, offset int64, data []byte) (int64, bool, error) {
	// 1. 在受限根目录打开文件，只在首片创建父目录和文件。
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	root, relative, err := w.openRoot(path)
	if err != nil {
		return 0, false, err
	}
	defer root.Close()
	flags := os.O_WRONLY | localNonblock
	if offset == 0 {
		if err := root.MkdirAll(filepath.Dir(relative), 0o755); err != nil {
			return 0, false, err
		}
		flags |= os.O_CREATE
	}
	file, err := root.OpenFile(relative, flags, 0o600)
	if errors.Is(err, os.ErrNotExist) && offset != 0 {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	// 2. 核对打开文件的大小，只在偏移匹配时写入。
	size, matched, err := appendFileAt(file, offset, data)
	return size, matched, errors.Join(err, file.Close())
}

// RenameFile 在同一受限根目录内改名。
func (w *localWorkspaceImpl) RenameFile(ctx context.Context, path, destination string) error {
	// 1. 解析新旧路径后改名。
	if err := ctx.Err(); err != nil {
		return err
	}
	root, relative, err := w.openRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	to, err := w.relativePath(destination)
	if err != nil {
		return err
	}
	return root.Rename(relative, to)
}

// GetMetadata 读取路径元数据，按参数选择是否跟随符号链接。
func (w *localWorkspaceImpl) GetMetadata(ctx context.Context, path string, followSymlinks bool) (*FileMetadata, error) {
	// 1. 检查取消，选择 Stat 或 Lstat 并转换元数据。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.opt.AllowedDirectory != "" {
		root, name, err := w.openRoot(path)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		stat := root.Lstat
		if followSymlinks {
			stat = root.Stat
		}
		info, err := stat(name)
		if err != nil {
			return nil, err
		}
		return newFileMetadata(info), nil
	}
	stat := os.Lstat
	if followSymlinks {
		stat = os.Stat
	}
	info, err := stat(path)
	if err != nil {
		return nil, err
	}
	return newFileMetadata(info), nil
}

// ReadDirectory 返回按名称排序的直接目录项。
func (w *localWorkspaceImpl) ReadDirectory(ctx context.Context, path string) ([]*DirectoryEntry, error) {
	// 1. 检查取消，读取目录并转换条目。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.opt.AllowedDirectory != "" {
		root, name, err := w.openRoot(path)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(name))
		if err != nil {
			return nil, err
		}
		return newDirectoryEntries(entries), nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	return newDirectoryEntries(entries), nil
}

// CreateDirectory 在工作区内递归创建目录。
func (w *localWorkspaceImpl) CreateDirectory(ctx context.Context, path string) error {
	// 1. 检查取消并打开受限根目录，按相对路径创建目录。
	if err := ctx.Err(); err != nil {
		return err
	}
	root, relative, err := w.openRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.MkdirAll(relative, 0o755)
}

// Remove 删除工作区内的文件或空目录。
func (w *localWorkspaceImpl) Remove(ctx context.Context, path string) error {
	// 1. 检查取消并打开受限根目录，删除目标后同步父目录。
	if err := ctx.Err(); err != nil {
		return err
	}
	root, relative, err := w.openRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(relative); err != nil {
		return err
	}
	return syncDirectory(root, filepath.Dir(relative))
}

// Dial 从本机建立网络连接。
func (w *localWorkspaceImpl) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	// 1. 使用 ctx 拨号指定网络和地址。
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

// GetHTTPProxy 按当前进程的 HTTP 代理环境变量选择代理。
func (w *localWorkspaceImpl) GetHTTPProxy(request *http.Request) (*url.URL, error) {
	// 1. 调用 ProxyFromEnvironment 读取 HTTPS_PROXY、HTTP_PROXY 和 NO_PROXY。
	return http.ProxyFromEnvironment(request)
}

// openRoot 打开工作区根目录并解析目标相对路径。
func (w *localWorkspaceImpl) openRoot(path string) (*os.Root, string, error) {
	// 1. 检查相对路径，越界时返回错误，否则打开 os.Root。
	relative, err := w.relativePath(path)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(cmp.Or(w.opt.AllowedDirectory, w.opt.RootDirectory))
	if err != nil {
		return nil, "", err
	}
	return root, relative, nil
}

// writeFileAtomically 通过临时文件提交目标内容。
func writeFileAtomically(root *os.Root, relative string, content []byte, mode fs.FileMode, createOnly bool) error {
	// 1. 在目标目录创建随机名称的临时文件。
	directory := filepath.Dir(relative)
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	temporary := filepath.Join(directory, ".openvaala-write-"+hex.EncodeToString(random))
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode.Perm())
	if err != nil {
		return err
	}
	// 2. 写入并同步临时文件，失败时删除临时文件。
	_, writeErr := file.Write(content)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		_ = root.Remove(temporary)
		return err
	}
	// 3. createOnly 用硬链接创建目标，其他情况改名覆盖；提交后同步目录。
	if createOnly {
		err = root.Link(temporary, relative)
		_ = root.Remove(temporary)
	} else if err = root.Rename(temporary, relative); err != nil {
		_ = root.Remove(temporary)
	}
	if err != nil {
		return err
	}
	return syncDirectory(root, directory)
}

// Close 不持有需要释放的资源，总是返回 nil。
func (w *localWorkspaceImpl) Close() error {
	// 1. 返回 nil。
	return nil
}

// lookUpLocalProgram 按进程工作目录和有效 PATH 解析可执行文件。
func lookUpLocalProgram(program, directory string, environment []string) (string, error) {
	// 1. 显式路径相对命令的工作目录解析。
	if filepath.Base(program) != program || filepath.VolumeName(program) != "" {
		return exec.LookPath(getAbsolutePath(directory, program))
	}
	// 2. 查找进程环境里最后设置的 PATH；未设置时沿用宿主 PATH。
	for i := len(environment) - 1; i >= 0; i-- {
		key, value, _ := strings.Cut(environment[i], "=")
		if key != "PATH" && !(os.PathSeparator == '\\' && strings.EqualFold(key, "PATH")) {
			continue
		}
		for _, entry := range filepath.SplitList(value) {
			if !filepath.IsAbs(entry) {
				continue
			}
			if found, err := exec.LookPath(filepath.Join(entry, program)); err == nil {
				return found, nil
			} else if errors.Is(err, fs.ErrPermission) {
				return "", err
			}
		}
		return "", &exec.Error{Name: program, Err: exec.ErrNotFound}
	}
	return exec.LookPath(program)
}

// relativePath 解析根内路径。受限请求只接受不含父目录段的相对路径。
func (w *localWorkspaceImpl) relativePath(name string) (string, error) {
	if w.opt.AllowedDirectory == "" {
		return getRelativePath(w.opt.RootDirectory, name)
	}
	root := cmp.Or(w.opt.AllowedDirectory, w.opt.RootDirectory)
	if filepath.IsAbs(name) {
		return getRelativePath(root, name)
	}
	if !filepath.IsLocal(name) {
		return "", ErrOutsideWorkspace
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == ".." {
			return "", ErrOutsideWorkspace
		}
	}
	return getRelativePath(root, filepath.Join(w.opt.RootDirectory, name))
}

// openRead 打开本机文件，受限时仅从 os.Root 打开。
func (w *localWorkspaceImpl) openRead(name string, flags int) (*os.File, error) {
	if w.opt.AllowedDirectory == "" {
		return os.OpenFile(getAbsolutePath(w.opt.RootDirectory, name), flags, 0)
	}
	root, path, err := w.openRoot(name)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.OpenFile(path, flags, 0)
}

// localOutput 只在子进程退出后读管道时计空闲时间。
type localOutput struct {
	file      *os.File
	mu        sync.Mutex
	isReading bool
	hasExited bool
	timer     *time.Timer
}

func (o *localOutput) armReadTimeout() {
	var timer *time.Timer
	timer = time.AfterFunc(time.Second, func() {
		o.mu.Lock()
		expired := o.timer == timer
		o.mu.Unlock()
		if expired {
			_ = o.file.Close()
		}
	})
	o.timer = timer
}

func (o *localOutput) Read(data []byte) (int, error) {
	o.mu.Lock()
	o.isReading = true
	if o.hasExited {
		o.armReadTimeout()
	}
	o.mu.Unlock()
	n, err := o.file.Read(data)
	o.mu.Lock()
	o.isReading = false
	if o.timer != nil {
		o.timer.Stop()
		o.timer = nil
	}
	o.mu.Unlock()
	return n, err
}

func (o *localOutput) finishProcess() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.hasExited = true
	if o.isReading {
		o.armReadTimeout()
	}
}
