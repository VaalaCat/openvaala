package connect

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"runtime"

	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// handleRequest 执行已认证的工作区操作；打开失败时结束附带流。
func (s *envdSession) handleRequest(ctx context.Context, req *envdlink.Request) (reply *envdlink.Reply, err error) {
	if req.Method == "desktop" {
		return s.runDesktop(ctx, req)
	}
	defer func() {
		if err != nil {
			err = workspace.GetEnvdRemoteError(err)
			for _, stream := range req.Streams {
				stream.CloseWithError(err)
			}
		}
	}()
	var params workspace.EnvdWorkspaceRequest
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return nil, err
	}
	if req.Method == "stop" || req.Method == "resize" || req.Method == "write_stdin" {
		s.mu.Lock()
		command := s.processes[params.ProcessID]
		var process workspace.Process
		if command != nil {
			process = command.process
		}
		s.mu.Unlock()
		if req.Method == "write_stdin" {
			if process == nil {
				return nil, io.ErrClosedPipe
			}
			count, err := process.WriteTerminalInput(req.Body)
			result := workspace.EnvdTerminalWriteResult{Count: count}
			if err != nil {
				result.Error = workspace.GetEnvdRemoteError(err)
			}
			return workspaceReply(result, nil)
		}
		if command == nil {
			return nil, nil
		}
		if req.Method == "stop" {
			command.cancel()
			return nil, nil
		}
		if process == nil {
			return nil, nil
		}
		return nil, process.ResizeTerminal(params.Rows, params.Cols)
	}
	opt := workspace.NewLocalWorkspaceOpt(params.RootDirectory)
	opt.AllowedDirectory = params.AllowedDirectory
	if params.Process != nil {
		opt.Shell = params.Process.Shell
	}
	local, err := workspace.NewLocalWorkspace(opt)
	if err != nil {
		return nil, err
	}

	switch req.Method {
	case "search_files", "search_matches":
		if params.Search == nil {
			return nil, errors.New("missing envd search request")
		}
		if opt.AllowedDirectory != "" && params.Search.Path != "" && !workspace.IsEnvdRelativePath(local.GetPathStyle(), params.Search.Path) {
			return nil, workspace.ErrOutsideWorkspace
		}
		searcher := workspace.NewWorkspaceSearcher(local, opt.AllowedDirectory != "" || runtime.GOOS == "windows")
		if req.Method == "search_files" {
			result, err := searcher.SearchFiles(ctx, *params.Search)
			return workspaceReply(result, err)
		}
		result, err := searcher.SearchMatches(ctx, *params.Search)
		return workspaceReply(result, err)
	case "read_file":
		result, err := local.ReadFile(ctx, params.Path, params.Offset, params.Limit)
		if err != nil {
			return nil, err
		}
		body := result.Content
		result.Content = nil
		resultJSON, err := json.Marshal(result)
		return &envdlink.Reply{Result: resultJSON, Body: body}, err
	case "write_file":
		return nil, local.WriteFile(ctx, params.Path, req.Body, params.Mode, params.CreateOnly)
	case "append_file":
		size, matched, err := local.(workspace.AppendableWorkspace).AppendFile(ctx, params.Path, params.Offset, req.Body)
		return workspaceReply(workspace.EnvdAppendResult{Size: size, Matched: matched}, err)
	case "rename_file":
		return nil, local.(workspace.AppendableWorkspace).RenameFile(ctx, params.Path, params.Destination)
	case "metadata":
		result, err := local.GetMetadata(ctx, params.Path, params.FollowSymlinks)
		return workspaceReply(result, err)
	case "read_directory":
		result, err := local.ReadDirectory(ctx, params.Path)
		return workspaceReply(result, err)
	case "create_directory":
		return nil, local.CreateDirectory(ctx, params.Path)
	case "remove":
		return nil, local.Remove(ctx, params.Path)
	case "open_file", "create_file", "dial", "copy_directory":
		if len(req.Streams) != 1 {
			return nil, errors.New("envd request requires one stream")
		}
		stream := req.Streams[0]
		switch req.Method {
		case "copy_directory":
			if opt.AllowedDirectory != "" {
				return nil, fs.ErrPermission
			}
			s.tasks.Go(func() {
				finishStream(stream, unpackDirectory(s.ctx, stream, workspace.GetWorkspaceAbsolutePath(local, params.RootDirectory, params.Path)))
			})
		case "open_file":
			reader, err := local.OpenFileReader(ctx, params.Path)
			if err != nil {
				return nil, err
			}
			s.tasks.Go(func() { defer reader.Close(); _, err := io.Copy(stream, reader); finishStream(stream, err) })
		case "create_file":
			writer, err := local.CreateFileWriter(ctx, params.Path, params.Mode)
			if err != nil {
				return nil, err
			}
			s.tasks.Go(func() {
				_, err := io.Copy(writer, stream)
				if err == nil {
					if file, ok := writer.(*os.File); ok {
						err = file.Sync()
					}
				}
				finishStream(stream, errors.Join(err, writer.Close()))
			})
		case "dial":
			if opt.AllowedDirectory != "" {
				return nil, fs.ErrPermission
			}
			conn, err := local.Dial(ctx, params.Network, params.Address)
			if err != nil {
				return nil, err
			}
			s.tasks.Go(func() { relaySocket(stream, conn) })
		}
		return nil, nil
	case "start":
		return nil, s.startProcess(ctx, local, params, req.Streams)
	default:
		return nil, errors.New("unknown envd request")
	}
}

func workspaceReply(result any, err error) (*envdlink.Reply, error) {
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(result)
	return &envdlink.Reply{Body: encoded}, err
}

func finishStream(stream envdlink.Stream, err error) {
	if err != nil {
		stream.CloseWithError(workspace.GetEnvdRemoteError(err))
		return
	}
	_ = stream.CloseWrite()
}

// relaySocket 转发套接字两端的字节，保留可用的 TCP 半关闭。
func relaySocket(stream envdlink.Stream, conn net.Conn) {
	defer conn.Close()
	stopReset := context.AfterFunc(stream.GetResetContext(), func() { _ = conn.Close() })
	defer stopReset()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := io.Copy(conn, stream); err != nil {
			conn.Close()
			return
		}
		if tcp, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = tcp.CloseWrite()
		} else {
			conn.Close()
		}
	}()
	_, err := io.Copy(stream, conn)
	if err != nil {
		_ = conn.Close()
	}
	finishStream(stream, err)
	<-done
}
