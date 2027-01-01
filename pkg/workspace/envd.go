package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

// EnvdWorkspaceOpt 描述 serve 使用的远程根目录及连接。
type EnvdWorkspaceOpt struct {
	RootDirectory      string
	Connection         envdlink.EnvdConnection
	Machine            defs.EnvdMachineInfo
	BrowserSessionName string
}

func NewEnvdWorkspaceOpt(root string, connection envdlink.EnvdConnection) *EnvdWorkspaceOpt {
	return &EnvdWorkspaceOpt{RootDirectory: root, Connection: connection}
}

// NewEnvdWorkspace 使用已登记的机器连接创建工作区。
func NewEnvdWorkspace(opt *EnvdWorkspaceOpt) (AppendableWorkspace, error) {
	if opt == nil || opt.Connection == nil || !IsAbsolutePath(opt.Machine.PathStyle, opt.RootDirectory) {
		return nil, errors.New("envd workspace requires a connection and absolute root directory")
	}
	w := &envdWorkspaceImpl{opt: *opt}
	w.opt.RootDirectory = CleanPath(opt.Machine.PathStyle, opt.RootDirectory)
	if _, root := GetWorkspaceFileAccess(w); root != "" && !IsWorkspacePathWithin(w, root, opt.RootDirectory) {
		return nil, ErrOutsideWorkspace
	}
	return w, nil
}

type envdWorkspaceImpl struct {
	opt                EnvdWorkspaceOpt
	restrictCopyTarget bool
}

// EnvdWorkspaceRequest 保存远程工作区和文件操作参数。
type EnvdWorkspaceRequest struct {
	Search           *SearchRequest      `json:"search,omitempty"`
	RootDirectory    string              `json:"root_directory"`
	AllowedDirectory string              `json:"allowed_directory,omitempty"`
	Path             string              `json:"path,omitempty"`
	Destination      string              `json:"destination,omitempty"`
	Offset           int64               `json:"offset,omitempty"`
	Limit            int                 `json:"limit,omitempty"`
	Mode             fs.FileMode         `json:"mode,omitempty"`
	CreateOnly       bool                `json:"create_only,omitempty"`
	FollowSymlinks   bool                `json:"follow_symlinks,omitempty"`
	Network          string              `json:"network,omitempty"`
	Address          string              `json:"address,omitempty"`
	Process          *EnvdProcessRequest `json:"process,omitempty"`
	ProcessID        string              `json:"process_id,omitempty"`
	Rows, Cols       uint16
}

// EnvdProcessRequest 保存可发送的命令参数，输入输出在独立流上收发。
type EnvdProcessRequest struct {
	Command, Program, Directory, Shell string
	Args, Env                          []string
	TTY, HasStdin                      bool
	Rows, Cols                         uint16
}

// EnvdProcessStatus 报告进程启动和退出结果。
type EnvdProcessStatus struct {
	ExitCode int
	Error    *envdlink.RemoteError
}

// EnvdTerminalWriteResult 保存 PTY 写入的实际字节数与可能的部分写入错误。
type EnvdTerminalWriteResult struct {
	Count int
	Error *envdlink.RemoteError
}

func (w *envdWorkspaceImpl) GetRootDirectory() string     { return w.opt.RootDirectory }
func (w *envdWorkspaceImpl) GetPathStyle() defs.PathStyle { return w.opt.Machine.PathStyle }
func (w *envdWorkspaceImpl) GetHomeDirectory(ctx context.Context) (string, error) {
	return w.opt.Machine.HomeDirectory, ctx.Err()
}
func (w *envdWorkspaceImpl) GetHTTPProxy(*http.Request) (*url.URL, error) { return nil, nil }
func (w *envdWorkspaceImpl) Close() error                                 { return nil }

// call 发送一次操作，保留正文和需要的流。
func (w *envdWorkspaceImpl) call(ctx context.Context, method string, input EnvdWorkspaceRequest, body []byte, result any) ([]byte, error) {
	if err := w.prepareRequest(method, &input); err != nil {
		return nil, err
	}
	params, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	reply, err := w.opt.Connection.Call(ctx, func(envdlink.Link) *envdlink.Request {
		return &envdlink.Request{Method: method, Params: params, Body: body}
	})
	if err != nil {
		return nil, resolveEnvdError(err)
	}
	if result != nil {
		resultJSON := reply.Body
		if method == "read_file" {
			resultJSON = reply.Result
		}
		err = json.Unmarshal(resultJSON, result)
	}
	return reply.Body, err
}

func (w *envdWorkspaceImpl) ReadFile(ctx context.Context, path string, offset int64, limit int) (*FileContent, error) {
	result := &FileContent{}
	var err error
	result.Content, err = w.call(ctx, "read_file", EnvdWorkspaceRequest{Path: path, Offset: offset, Limit: limit}, nil, result)
	return result, err
}
func (w *envdWorkspaceImpl) WriteFile(ctx context.Context, path string, body []byte, mode fs.FileMode, createOnly bool) error {
	_, err := w.call(ctx, "write_file", EnvdWorkspaceRequest{Path: path, Mode: mode, CreateOnly: createOnly}, body, nil)
	return err
}
func (w *envdWorkspaceImpl) AppendFile(ctx context.Context, path string, offset int64, data []byte) (int64, bool, error) {
	var result EnvdAppendResult
	_, err := w.call(ctx, "append_file", EnvdWorkspaceRequest{Path: path, Offset: offset}, data, &result)
	return result.Size, result.Matched, err
}

type EnvdAppendResult struct {
	Size    int64
	Matched bool
}

func (w *envdWorkspaceImpl) RenameFile(ctx context.Context, path, destination string) error {
	_, err := w.call(ctx, "rename_file", EnvdWorkspaceRequest{Path: path, Destination: destination}, nil, nil)
	return err
}
func (w *envdWorkspaceImpl) GetMetadata(ctx context.Context, path string, follow bool) (*FileMetadata, error) {
	result := &FileMetadata{}
	_, err := w.call(ctx, "metadata", EnvdWorkspaceRequest{Path: path, FollowSymlinks: follow}, nil, result)
	return result, err
}
func (w *envdWorkspaceImpl) ReadDirectory(ctx context.Context, path string) ([]*DirectoryEntry, error) {
	var entries []*DirectoryEntry
	if _, err := w.call(ctx, "read_directory", EnvdWorkspaceRequest{Path: path}, nil, &entries); err != nil {
		return nil, err
	}
	// 1. 只交付目标机器上合法的直接子项。
	style := w.GetPathStyle()
	for _, entry := range entries {
		if entry == nil || entry.Name == "" || entry.Name == "." || strings.ContainsAny(entry.Name, "/\x00") ||
			!IsEnvdRelativePath(style, entry.Name) || (style == defs.PathStyleWindows && strings.Contains(entry.Name, `\`)) {
			return nil, errors.New("invalid envd directory entry")
		}
	}
	return entries, nil
}
func (w *envdWorkspaceImpl) CreateDirectory(ctx context.Context, path string) error {
	_, err := w.call(ctx, "create_directory", EnvdWorkspaceRequest{Path: path}, nil, nil)
	return err
}
func (w *envdWorkspaceImpl) Remove(ctx context.Context, path string) error {
	_, err := w.call(ctx, "remove", EnvdWorkspaceRequest{Path: path}, nil, nil)
	return err
}

// openStream 等待对端打开文件或套接字，再交付数据流。
func (w *envdWorkspaceImpl) openStream(ctx context.Context, method string, params EnvdWorkspaceRequest, resumable bool) (envdlink.Stream, error) {
	if err := w.prepareRequest(method, &params); err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(params)
	priority := envdlink.P1
	if (method == "open_file" || method == "create_file") && ctx.Value(copyFileStreamKey{}) != nil {
		priority = envdlink.P3
	}
	var stream envdlink.Stream
	_, err := w.opt.Connection.Call(ctx, func(link envdlink.Link) *envdlink.Request {
		stream = link.OpenStream(envdlink.StreamOpt{Priority: priority, IsResumable: resumable})
		return &envdlink.Request{Method: method, Params: encoded, Streams: []envdlink.Stream{stream}}
	})
	if err != nil {
		if stream != nil {
			stream.CloseWithError(err)
		}
		return nil, resolveEnvdError(err)
	}
	return stream, nil
}

func (w *envdWorkspaceImpl) OpenFileReader(ctx context.Context, path string) (io.ReadCloser, error) {
	return w.openStream(ctx, "open_file", EnvdWorkspaceRequest{Path: path}, true)
}
func (w *envdWorkspaceImpl) CreateFileWriter(ctx context.Context, path string, mode fs.FileMode) (io.WriteCloser, error) {
	stream, err := w.openStream(ctx, "create_file", EnvdWorkspaceRequest{Path: path, Mode: mode}, true)
	if err != nil {
		return nil, err
	}
	return &envdFileWriter{Stream: stream}, nil
}

type envdFileWriter struct {
	envdlink.Stream
	closed sync.Once
	err    error
}

// Close 结束写入并等待远端确认文件写完。
func (w *envdFileWriter) Close() error {
	w.closed.Do(func() {
		defer w.Stream.Close()
		if w.err = w.CloseWrite(); w.err != nil {
			return
		}
		_, w.err = io.Copy(io.Discard, w.Stream)
	})
	return resolveEnvdError(w.err)
}

// prepareRequest 把工作区内的规范路径转成相对路径，限根检查由机器端执行。
func (w *envdWorkspaceImpl) prepareRequest(method string, params *EnvdWorkspaceRequest) error {
	// 1. 按执行器当前权限检查新请求。
	capabilities, allowedDirectory := w.opt.Connection.GetCapabilities()
	canRunCommands := slices.Contains(capabilities, defs.ExecutorCapabilityCommand)
	switch method {
	case "resize":
		return nil
	case "metadata", "read_directory":
		if capabilities != nil && !canRunCommands && !slices.Contains(capabilities, defs.ExecutorCapabilityFile) {
			return fs.ErrPermission
		}
	case "dial":
		// 拨号由调用所用的能力检查权限，不受文件根目录限制。
	default:
		if capabilities != nil && !slices.Contains(capabilities, defs.ExecutorCapabilityFile) {
			return fs.ErrPermission
		}
	}
	// 2. 受限请求仍以当前目录为起点，由机器在配置根内打开文件。
	params.RootDirectory = w.opt.RootDirectory
	if capabilities != nil && !canRunCommands && method != "dial" {
		params.AllowedDirectory = allowedDirectory
		if !IsWorkspacePathWithin(w, params.AllowedDirectory, params.RootDirectory) {
			return ErrOutsideWorkspace
		}
	}
	if w.restrictCopyTarget && params.AllowedDirectory == "" {
		params.AllowedDirectory = params.RootDirectory
	}
	return nil
}

// IsEnvdWorkspaceOffline 这是不是一台当前离线的反向机器？
func IsEnvdWorkspaceOffline(ws Workspace) bool {
	connection := GetEnvdWorkspaceConnection(ws)
	if connection == nil {
		return false
	}
	status, _ := connection.GetStatus()
	return status != defs.EnvdOnline
}

// GetEnvdWorkspaceConnection 返回由当前反向机器提供的连接；其他工作区返回 nil。
func GetEnvdWorkspaceConnection(ws Workspace) envdlink.EnvdConnection {
	// 1. 取出该工作区共享的机器连接。
	if remote, ok := ws.(*envdWorkspaceImpl); ok {
		return remote.opt.Connection
	}
	return nil
}

// ErrEnvdOffline 表示读取期间反向机器离线。
var ErrEnvdOffline = errors.New("executor is offline")

// WithEnvdOnline 在反向机器离线时取消整次读取；其他工作区沿用传入的 ctx。
func WithEnvdOnline(ctx context.Context, ws Workspace) (context.Context, context.CancelFunc) {
	// 1. 当前离线立即取消；在线时订阅状态变化，取消时释放订阅任务。
	connection := GetEnvdWorkspaceConnection(ws)
	if connection == nil {
		return ctx, func() {}
	}
	readCtx, cancel := context.WithCancelCause(ctx)
	status, changed := connection.GetStatus()
	if status != defs.EnvdOnline {
		cancel(ErrEnvdOffline)
		return readCtx, func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for status == defs.EnvdOnline {
			select {
			case <-readCtx.Done():
				return
			case <-changed:
				status, changed = connection.GetStatus()
			}
		}
		cancel(ErrEnvdOffline)
	}()
	return readCtx, func() { cancel(nil); <-done }
}

// GetWorkspaceFileAccess 返回工作区是否允许文件访问以及受限时的配置目录。
func GetWorkspaceFileAccess(ws Workspace) (allowed bool, root string) {
	if remote, ok := ws.(*envdWorkspaceImpl); ok {
		capabilities, allowedDirectory := remote.opt.Connection.GetCapabilities()
		if capabilities != nil {
			if !slices.Contains(capabilities, defs.ExecutorCapabilityCommand) {
				root = allowedDirectory
			}
			return slices.Contains(capabilities, defs.ExecutorCapabilityFile), root
		}
	}
	return true, ""
}

// IsWorkspaceCommandAllowed 当前工作区是否允许新命令请求？
func IsWorkspaceCommandAllowed(ws Workspace) bool {
	if remote, ok := ws.(*envdWorkspaceImpl); ok {
		capabilities, _ := remote.opt.Connection.GetCapabilities()
		return capabilities == nil || slices.Contains(capabilities, defs.ExecutorCapabilityCommand)
	}
	return true
}

// CheckWorkspaceInputPath 检查工具原始路径是否符合受限工作区的路径规则。
func CheckWorkspaceInputPath(ws Workspace, name string) error {
	if remote, ok := ws.(*envdWorkspaceImpl); ok {
		capabilities, _ := remote.opt.Connection.GetCapabilities()
		if capabilities != nil && !slices.Contains(capabilities, defs.ExecutorCapabilityCommand) && name != "" && !IsEnvdRelativePath(ws.GetPathStyle(), name) {
			return ErrOutsideWorkspace
		}
	}
	return nil
}

func (w *envdWorkspaceImpl) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	return w.dial(ctx, network, address, defs.ExecutorCapabilityCommand, true)
}

// DialInteractive 打开浏览器或桌面接入，反向机器掉线后不补发环节内的输入。
func DialInteractive(ctx context.Context, ws Workspace, network, address string, capability defs.ExecutorCapability) (net.Conn, error) {
	// 1. 反向机器为交互会话使用不续接的流；本机和 SSH 沿用原拨号。
	if remote, ok := ws.(*envdWorkspaceImpl); ok {
		return remote.dial(ctx, network, address, capability, false)
	}
	return ws.Dial(ctx, network, address)
}

func (w *envdWorkspaceImpl) dial(ctx context.Context, network, address string, capability defs.ExecutorCapability, resumable bool) (net.Conn, error) {
	// 1. 使用本次拨号的能力检查当前权限。
	capabilities, _ := w.opt.Connection.GetCapabilities()
	if capabilities != nil && !slices.Contains(capabilities, capability) {
		return nil, fs.ErrPermission
	}
	stream, err := w.openStream(ctx, "dial", EnvdWorkspaceRequest{Network: network, Address: address}, resumable)
	if err != nil {
		return nil, err
	}
	return &envdNetConn{Stream: stream, remote: envdAddr{network, address}}, nil
}

type envdNetConn struct {
	envdlink.Stream
	remote envdAddr
}
type envdAddr struct{ network, address string }

func (a envdAddr) Network() string                    { return a.network }
func (a envdAddr) String() string                     { return a.address }
func (c *envdNetConn) LocalAddr() net.Addr            { return envdAddr{network: c.remote.network} }
func (c *envdNetConn) RemoteAddr() net.Addr           { return c.remote }
func (*envdNetConn) SetDeadline(time.Time) error      { return errors.ErrUnsupported }
func (*envdNetConn) SetReadDeadline(time.Time) error  { return errors.ErrUnsupported }
func (*envdNetConn) SetWriteDeadline(time.Time) error { return errors.ErrUnsupported }

// GetEnvdRemoteError 编码工作区错误，保留调用方识别的错误类别。
func GetEnvdRemoteError(err error) *envdlink.RemoteError {
	var invalid *InvalidSearchPathError
	if errors.As(err, &invalid) {
		return &envdlink.RemoteError{Code: "search_path", Message: err.Error()}
	}
	var remote *envdlink.RemoteError
	if errors.As(err, &remote) {
		return remote
	}
	for _, entry := range envdWorkspaceErrors {
		if errors.Is(err, entry.err) {
			return &envdlink.RemoteError{Code: entry.code, Message: err.Error()}
		}
	}
	return envdlink.GetRemoteError(err)
}

var envdWorkspaceErrors = []struct {
	code string
	err  error
}{
	{"not_regular_file", ErrNotRegularFile}, {"outside_workspace", ErrOutsideWorkspace}, {"tty_unsupported", ErrTTYUnsupported}, {"tty_input_unsupported", ErrTTYInputUnsupported}, {"tty_stdin_unsupported", ErrTTYStdinUnsupported},
}

func resolveEnvdError(err error) error {
	var remote *envdlink.RemoteError
	if errors.As(err, &remote) {
		if remote.Code == "search_path" {
			return &InvalidSearchPathError{message: remote.Message}
		}
		for _, entry := range envdWorkspaceErrors {
			if entry.code == remote.Code {
				return envdWorkspaceError{RemoteError: remote, cause: entry.err}
			}
		}
	}
	return err
}

type envdWorkspaceError struct {
	*envdlink.RemoteError
	cause error
}

func (e envdWorkspaceError) Is(err error) bool { return err == e.cause }

func (w *envdWorkspaceImpl) SearchFiles(ctx context.Context, request SearchRequest) (*GlobResult, error) {
	var result GlobResult
	_, err := w.call(ctx, "search_files", EnvdWorkspaceRequest{Search: &request}, nil, &result)
	return &result, err
}
func (w *envdWorkspaceImpl) SearchMatches(ctx context.Context, request SearchRequest) (*GrepResult, error) {
	var result GrepResult
	_, err := w.call(ctx, "search_matches", EnvdWorkspaceRequest{Search: &request}, nil, &result)
	return &result, err
}

// IsEnvdRelativePath 路径是否未指定盘符、根或父目录？
func IsEnvdRelativePath(style defs.PathStyle, name string) bool {
	if style == defs.PathStyleWindows {
		if !IsLocalWindowsPath(name) {
			return false
		}
		name = strings.ReplaceAll(name, `\`, "/")
	}
	return !IsAbsolutePath(style, name) && !slices.Contains(strings.Split(name, "/"), "..")
}
