package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/prompt"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

type copyFileToolImpl struct {
	*executor.BaseTool[copyFileArgs]
	targetID string
	target   workspace.Workspace
	sources  map[string]workspace.Workspace
}

type copyFileArgs struct {
	SourceExecutor string `json:"source_executor" jsonschema:"required,minLength=1,description=源文件所在的 Executor"`
	SourcePath     string `json:"source_path" jsonschema:"required,minLength=1,description=源文件路径，范围同 read_file"`
	TargetPath     string `json:"target_path" jsonschema:"required,minLength=1,description=目标文件路径，范围同 write_file"`
	Overwrite      bool   `json:"overwrite,omitempty" jsonschema:"description=是否替换已有文件,default=false"`
}

func newCopyFileTool(targetID string, target workspace.Workspace, sources map[string]workspace.Workspace) (executor.Tool, error) {
	base, err := executor.NewBaseTool[copyFileArgs](&executor.BaseToolOpt{Name: "copy_file", Description: prompt.CopyFileDescription})
	if err != nil {
		return nil, err
	}
	return &copyFileToolImpl{BaseTool: base, targetID: targetID, target: target, sources: sources}, nil
}

// Execute 在两个执行环境之间复制普通文件并报告写入进度。
func (t *copyFileToolImpl) Execute(ctx context.Context, call *defs.Item, progress chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 选取来源工作区，分别按读写工具规则检查路径。
	callID := call.ToolCall.CallID
	args, err := t.ParseArguments(call.ToolCall.Arguments)
	if err != nil {
		return newInvalidArgumentsResult(callID, err)
	}
	source := t.sources[args.SourceExecutor]
	if source == nil {
		return newInvalidArgumentsResult(callID, fmt.Errorf("source executor %q is unavailable for file copy", args.SourceExecutor))
	}
	sourcePath, err := resolveReadPath(source, args.SourcePath)
	if err != nil {
		return newInvalidArgumentsResult(callID, err)
	}
	targetPath, err := normalizeWritePath(t.target, args.TargetPath)
	if err != nil {
		return newInvalidArgumentsResult(callID, err)
	}
	// 2. 转发字节进度，返回两端位置和最终写入量。
	result, err := workspace.CopyRegularFile(ctx, source, sourcePath, t.target, targetPath, workspace.FileCopyOpt{
		Overwrite:    args.Overwrite,
		SameExecutor: args.SourceExecutor == t.targetID,
		Progress: func(copied, total int64) {
			content, _ := json.Marshal(map[string]int64{"bytes": copied, "total": total})
			select {
			case progress <- &executor.ExecutionProgressEvent{CallID: callID, Stream: executor.ExecutionStreamTypeFileCopy, Content: content}:
			case <-ctx.Done():
			}
		},
	})
	if ctx.Err() != nil {
		return encodeContextError(callID, ctx.Err())
	}
	if err != nil {
		return newFileWriteErrorResult(callID, "copy_failed", err)
	}
	return encodeToolResult(callID, struct {
		SourceExecutor string `json:"source_executor"`
		SourcePath     string `json:"source_path"`
		Executor       string `json:"executor"`
		workspace.FileCopyResult
	}{args.SourceExecutor, args.SourcePath, t.targetID, result}, nil)
}
