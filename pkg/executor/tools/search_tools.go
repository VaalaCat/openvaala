package tools

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/prompt"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// globToolImpl 是 glob 工具：按通配符列出工作区里的文件路径。
type globToolImpl struct {
	*executor.BaseTool[globArguments]

	searcher workspace.Searcher
}

// grepToolImpl 是 grep 工具：用正则逐行搜索文件内容。
type grepToolImpl struct {
	*executor.BaseTool[grepArguments]

	searcher workspace.Searcher
}

// SearchToolsOpt 是搜索工具的工作区和搜索方式。
type SearchToolsOpt struct {
	Workspace workspace.Workspace
	// IsWalkOnly 是否只用 Workspace 遍历？virtual 和 memory 为 true，不探测、不启动进程。
	IsWalkOnly bool
}

// NewSearchToolsOpt 创建通过探测选择搜索方式的配置。
func NewSearchToolsOpt(work workspace.Workspace) *SearchToolsOpt {
	// 1. 保存工作区，默认通过探测选择搜索方式。
	return &SearchToolsOpt{Workspace: work}
}

// WithWalkOnly 改为只用 Workspace 遍历。
func (opt *SearchToolsOpt) WithWalkOnly() *SearchToolsOpt {
	// 1. 标记不探测、不启动进程。
	opt.IsWalkOnly = true
	return opt
}

// NewSearchTools 创建共用同一个 workspaceSearcher 的 glob 和 grep。
func NewSearchTools(opt *SearchToolsOpt) ([]executor.Tool, error) {
	// 1. 校验工作区，复制配置，两个工具共用同一个搜索器。
	if opt == nil || opt.Workspace == nil {
		return nil, errors.New("search tools require a workspace")
	}
	searcher := workspace.NewWorkspaceSearcher(opt.Workspace, opt.IsWalkOnly)
	// 2. 生成两个工具的参数定义。
	globBase, err := executor.NewBaseTool[globArguments](&executor.BaseToolOpt{
		Name:        "glob",
		Description: prompt.GlobDescription,
	})
	if err != nil {
		return nil, err
	}
	grepBase, err := executor.NewBaseTool[grepArguments](&executor.BaseToolOpt{
		Name:        "grep",
		Description: prompt.GrepDescription,
	})
	if err != nil {
		return nil, err
	}
	return []executor.Tool{
		&globToolImpl{BaseTool: globBase, searcher: searcher},
		&grepToolImpl{BaseTool: grepBase, searcher: searcher},
	}, nil
}

// globArguments 是 glob 的参数。
type globArguments struct {
	Pattern string `json:"pattern" jsonschema:"description=路径通配符，相对 path，例如 **/*.go、src/**/test_*.py,minLength=1"`
	Path    string `json:"path,omitempty" jsonschema:"description=从哪个目录开始找：相对工作区根目录，也可以用绝对路径；省略时是工作区根目录"`
	Limit   int    `json:"limit,omitempty" jsonschema:"description=最多返回的路径数,minimum=1,maximum=1000,default=100"`
}

// grepArguments 是 grep 的参数。
type grepArguments struct {
	Pattern    string `json:"pattern" jsonschema:"description=逐行匹配的正则，只用 rg 和 POSIX 扩展正则共有的写法,minLength=1"`
	Path       string `json:"path,omitempty" jsonschema:"description=搜索的目录或文件：相对工作区根目录，也可以用绝对路径；省略时是工作区根目录"`
	Glob       string `json:"glob,omitempty" jsonschema:"description=只搜路径匹配这个通配符的文件，相对 path，例如 *.go"`
	IgnoreCase bool   `json:"ignore_case,omitempty" jsonschema:"description=是否忽略大小写"`
	Limit      int    `json:"limit,omitempty" jsonschema:"description=最多返回的匹配行数,minimum=1,maximum=1000,default=100"`
}

// Execute 按通配符列出文件路径。
func (t *globToolImpl) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 解析参数并校验通配符。
	callID := call.ToolCall.CallID
	arguments, err := t.ParseArguments(call.ToolCall.Arguments)
	if err != nil {
		return newInvalidArgumentsResult(callID, err)
	}
	if !doublestar.ValidatePattern(arguments.Pattern) {
		return newInvalidArgumentsResult(callID, fmt.Errorf("invalid glob pattern %q", arguments.Pattern))
	}
	// 2. 确认搜索起点是目录，列出匹配的路径。
	result, err := t.searcher.SearchFiles(ctx, workspace.SearchRequest{Path: arguments.Path, Glob: arguments.Pattern, Limit: arguments.Limit})
	if err != nil {
		return newSearchFailedResult(ctx, callID, err)
	}
	execution := encodeToolResult(callID, result, nil)
	execution.Result.Truncated = result.IsTruncated
	return execution
}

// Execute 用正则逐行搜索文件内容。
func (t *grepToolImpl) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 解析参数；正则要能编译，且不带 (? 开头的分组；通配符要合法。
	callID := call.ToolCall.CallID
	arguments, err := t.ParseArguments(call.ToolCall.Arguments)
	if err != nil {
		return newInvalidArgumentsResult(callID, err)
	}
	if _, err := regexp.Compile(arguments.Pattern); err != nil {
		return newInvalidArgumentsResult(callID, fmt.Errorf("invalid grep pattern %q: %w", arguments.Pattern, err))
	}
	if isExtensionGroupPattern(arguments.Pattern) {
		return newInvalidArgumentsResult(callID, fmt.Errorf("grep pattern %q uses a (?...) group; POSIX regex does not support it, use ignore_case for case-insensitive matching", arguments.Pattern))
	}
	if arguments.Glob != "" && !doublestar.ValidatePattern(arguments.Glob) {
		return newInvalidArgumentsResult(callID, fmt.Errorf("invalid glob pattern %q", arguments.Glob))
	}
	// 2. 确认搜索起点存在；起点是文件时 glob 不起作用。
	result, err := t.searcher.SearchMatches(ctx, workspace.SearchRequest{Path: arguments.Path, Pattern: arguments.Pattern, Glob: arguments.Glob, IgnoreCase: arguments.IgnoreCase, Limit: arguments.Limit})
	if err != nil {
		return newSearchFailedResult(ctx, callID, err)
	}
	execution := encodeToolResult(callID, result, nil)
	execution.Result.Truncated = result.IsTruncated
	return execution
}
