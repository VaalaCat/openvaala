package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/prompt"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

type writeFileToolImpl struct {
	*executor.BaseTool[writeFileArgs]
	workspace workspace.Workspace
}

// WriteFileToolOpt 保存文件工具使用的工作区。
type WriteFileToolOpt struct {
	Workspace workspace.Workspace
}

// NewWriteFileToolOpt 保存文件工具使用的工作区。
func NewWriteFileToolOpt(toolWorkspace workspace.Workspace) *WriteFileToolOpt {
	// 1. 创建绑定工作区的配置。
	return &WriteFileToolOpt{Workspace: toolWorkspace}
}

// NewWriteFileTool 校验配置并创建文件工具。
func NewWriteFileTool(opt *WriteFileToolOpt) (executor.Tool, error) {
	// 1. 校验工作区并生成参数定义。
	if opt == nil || opt.Workspace == nil {
		return nil, errors.New("write_file requires a workspace")
	}
	baseTool, err := executor.NewBaseTool[writeFileArgs](&executor.BaseToolOpt{
		Name:        "write_file",
		Description: prompt.WriteFileDescription,
	})
	if err != nil {
		return nil, err
	}
	return &writeFileToolImpl{
		BaseTool:  baseTool,
		workspace: opt.Workspace,
	}, nil
}

type writeFileArgs struct {
	Path    string `json:"path"    jsonschema:"required,minLength=1,description=目标文件路径；相对路径以工作区根目录为基准，也可使用工作区内的绝对路径"`
	Content string `json:"content" jsonschema:"required,description=写入文件的完整 UTF-8 文本内容；传空字符串可创建空文件"`
}

type writeFileResult struct {
	Path    string `json:"path"`
	Created bool   `json:"created"`
	Bytes   int    `json:"bytes"`
}

// Execute 新建或覆写工作区中的普通文件。
func (t *writeFileToolImpl) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 校验调用参数、目标路径和内容大小。
	callID := call.ToolCall.CallID
	arguments, err := t.ParseArguments(call.ToolCall.Arguments)
	if err != nil {
		return newInvalidArgumentsResult(callID, err)
	}
	rootDirectory := t.workspace.GetRootDirectory()
	relativePath, err := normalizeWritePath(t.workspace, arguments.Path)
	if err != nil {
		return newInvalidArgumentsResult(callID, err)
	}
	if len(arguments.Content) > maxTextFileBytes {
		return newInvalidArgumentsResult(callID, fmt.Errorf("content for %q exceeds the 16 MiB file size limit", relativePath))
	}

	// 2. 检查目标本身；新建时创建父目录，覆写时保留已有权限。
	absolutePath := workspace.GetWorkspaceAbsolutePath(t.workspace, rootDirectory, relativePath)
	metadata, err := t.workspace.GetMetadata(ctx, absolutePath, false)
	created := errors.Is(err, fs.ErrNotExist)
	mode := fs.FileMode(0o644)
	switch {
	case created:
		if parent := workspace.GetWorkspaceParentPath(t.workspace, absolutePath); parent != rootDirectory {
			if err := t.workspace.CreateDirectory(ctx, parent); err != nil {
				return newFileWriteErrorResult(callID, "write_failed", fmt.Errorf("create parent directory for %q: %w", relativePath, err))
			}
		}
	case err != nil:
		return newFileWriteErrorResult(callID, "write_failed", fmt.Errorf("inspect target %q: %w", relativePath, err))
	case !metadata.IsFile:
		return newFileWriteErrorResult(callID, "write_failed", fmt.Errorf("target %q is a %s, not a regular file", relativePath, describeFileType(metadata)))
	default:
		mode = metadata.Mode
	}

	// 3. 写入完整内容，返回相对路径、是否新建和字节数。
	if err := t.workspace.WriteFile(ctx, absolutePath, []byte(arguments.Content), mode, created); err != nil {
		return newFileWriteErrorResult(callID, "write_failed", fmt.Errorf("write %q: %w", relativePath, err))
	}
	return encodeToolResult(callID, writeFileResult{
		Path:    relativePath,
		Created: created,
		Bytes:   len(arguments.Content),
	}, nil)
}
