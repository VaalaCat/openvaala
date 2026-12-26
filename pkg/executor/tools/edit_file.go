package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/prompt"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

type editFileToolImpl struct {
	*executor.BaseTool[editFileArgs]
	workspace workspace.Workspace
}

// EditFileToolOpt 保存文件工具使用的工作区。
type EditFileToolOpt struct {
	Workspace workspace.Workspace
}

// NewEditFileToolOpt 保存文件工具使用的工作区。
func NewEditFileToolOpt(toolWorkspace workspace.Workspace) *EditFileToolOpt {
	// 1. 创建绑定工作区的配置。
	return &EditFileToolOpt{Workspace: toolWorkspace}
}

// NewEditFileTool 校验配置并创建文件工具。
func NewEditFileTool(opt *EditFileToolOpt) (executor.Tool, error) {
	// 1. 校验工作区并生成参数定义。
	if opt == nil || opt.Workspace == nil {
		return nil, errors.New("edit_file requires a workspace")
	}
	baseTool, err := executor.NewBaseTool[editFileArgs](&executor.BaseToolOpt{
		Name:        "edit_file",
		Description: prompt.EditFileDescription,
	})
	if err != nil {
		return nil, err
	}
	return &editFileToolImpl{
		BaseTool:  baseTool,
		workspace: opt.Workspace,
	}, nil
}

type editFileArgs struct {
	Path  string         `json:"path"  jsonschema:"required,minLength=1,description=目标文件路径；相对路径以工作区根目录为基准，也可使用工作区内的绝对路径"`
	Edits []fileTextEdit `json:"edits" jsonschema:"required,minItems=1,description=按顺序应用的替换列表，至少 1 项；全部通过后一次性写盘"`
}

type fileTextEdit struct {
	OldText    string `json:"old_text"              jsonschema:"required,minLength=1,description=要替换的原文片段（非空）；默认须在文件中恰好匹配 1 次"`
	NewText    string `json:"new_text"              jsonschema:"required,description=替换后的新文本；传空字符串表示删除匹配的片段"`
	ReplaceAll bool   `json:"replace_all,omitempty" jsonschema:"description=为 true 时替换文件中全部匹配的 old_text；默认 false（要求唯一匹配）"`
}

type editFileResult struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
}

// maxEditWorkingBytes 是顺序替换期间内存中文本的字节数上限。
const maxEditWorkingBytes = 64 << 20

// Execute 按顺序应用文本替换，全部通过后写回原文件。
func (t *editFileToolImpl) Execute(ctx context.Context, call *defs.Item, _ chan<- *executor.ExecutionProgressEvent) *executor.ToolExecutionResult {
	// 1. 解析调用参数和目标路径，拒绝内容相同的替换项。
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
	for index, edit := range arguments.Edits {
		if edit.OldText == edit.NewText {
			return newInvalidArgumentsResult(callID, fmt.Errorf("edit %d of %d: old_text and new_text are identical", index+1, len(arguments.Edits)))
		}
	}

	// 2. 检查目标本身并读取不超过 16 MiB 的普通文件。
	absolutePath := workspace.GetWorkspaceAbsolutePath(t.workspace, rootDirectory, relativePath)
	metadata, err := t.workspace.GetMetadata(ctx, absolutePath, false)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return newFileWriteErrorResult(callID, "edit_failed", fmt.Errorf("target %q does not exist; use write_file to create it", relativePath))
	case err != nil:
		return newFileWriteErrorResult(callID, "edit_failed", fmt.Errorf("inspect target %q: %w", relativePath, err))
	case !metadata.IsFile:
		return newFileWriteErrorResult(callID, "edit_failed", fmt.Errorf("target %q is a %s, not a regular file", relativePath, describeFileType(metadata)))
	case metadata.Size > maxTextFileBytes:
		return newFileWriteErrorResult(callID, "edit_failed", fmt.Errorf("target %q exceeds the 16 MiB file size limit", relativePath))
	}
	fileContent, err := t.workspace.ReadFile(ctx, absolutePath, 0, maxTextFileBytes+1)
	if err != nil {
		return newFileWriteErrorResult(callID, "edit_failed", fmt.Errorf("read %q: %w", relativePath, err))
	}
	if len(fileContent.Content) > maxTextFileBytes || !fileContent.EOF {
		return newFileWriteErrorResult(callID, "edit_failed", fmt.Errorf("target %q exceeds the 16 MiB file size limit", relativePath))
	}

	// 3. 按顺序在内存里替换，找不到或无法唯一定位时返回原因，不写盘。
	content := string(fileContent.Content)
	newline := getFileLineEnding(content)
	replacements := 0
	for index, edit := range arguments.Edits {
		maxBytes := maxEditWorkingBytes
		if index+1 == len(arguments.Edits) {
			maxBytes = maxTextFileBytes
		}
		updated, count, tooLarge := applyFileTextEdit(content, newline, edit, maxBytes)
		var err error
		switch {
		case count == 0:
			err = fmt.Errorf("edit %d of %d: old_text not found in %q; no changes were written. Call read_file to verify the current file content and retry.", index+1, len(arguments.Edits), relativePath)
		case count > 1 && !edit.ReplaceAll:
			err = fmt.Errorf("edit %d of %d: old_text matched %d occurrences in %q; no changes were written. Include more surrounding lines in old_text for a unique match, or set replace_all=true.", index+1, len(arguments.Edits), count, relativePath)
		case tooLarge:
			err = fmt.Errorf("edit %d of %d: updated file %q exceeds the %d MiB file size limit; no changes were written", index+1, len(arguments.Edits), relativePath, maxBytes>>20)
		}
		if err != nil {
			return newFileWriteErrorResult(callID, "edit_failed", err)
		}
		content, replacements = updated, replacements+count
	}

	// 4. 保留原权限一次写盘，返回相对路径和替换总数。
	if err := t.workspace.WriteFile(ctx, absolutePath, []byte(content), metadata.Mode, false); err != nil {
		return newFileWriteErrorResult(callID, "edit_failed", fmt.Errorf("write %q: %w", relativePath, err))
	}
	return encodeToolResult(callID, editFileResult{
		Path:         relativePath,
		Replacements: replacements,
	}, nil)
}

// applyFileTextEdit 应用最先命中的替换规则，返回命中数和大小检查结果。
func applyFileTextEdit(content, newline string, edit fileTextEdit, maxBytes int) (string, int, bool) {
	// 1. 先按字面搜索；未命中才统一换行再搜索。
	oldText := edit.OldText
	newText := strings.ReplaceAll(edit.NewText, "\r\n", "\n")
	updated, count, tooLarge := replaceFileTextLiteral(content, oldText, restoreFileLineEnding(newText, newline), "\n", maxBytes, edit.ReplaceAll, true)
	if count != 0 {
		return updated, count, tooLarge
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	oldText = strings.ReplaceAll(oldText, "\r\n", "\n")
	updated, count, tooLarge = replaceFileTextLiteral(content, oldText, newText, newline, maxBytes, edit.ReplaceAll, false)
	if count != 0 {
		return restoreFileLineEnding(updated, newline), count, tooLarge
	}
	// 2. 按完整行忽略行尾空白；未命中才比较整块缩进。
	updated, count, tooLarge = replaceFileTextLines(content, oldText, newText, newline, maxBytes, edit.ReplaceAll, false)
	if count != 0 {
		return updated, count, tooLarge
	}
	return replaceFileTextLines(content, oldText, newText, newline, maxBytes, edit.ReplaceAll, true)
}

// replaceFileTextLiteral 按字面匹配替换，返回命中数和大小检查结果。
func replaceFileTextLiteral(content, oldText, newText, newline string, maxBytes int, replaceAll, exact bool) (string, int, bool) {
	// 1. 整体替换且匹配不会切开 CRLF 时，按非重叠命中计算大小并替换。
	protectCRLF := exact && (strings.HasPrefix(oldText, "\n") || strings.HasSuffix(oldText, "\r")) && strings.Contains(content, "\r\n")
	if replaceAll && !protectCRLF {
		count := strings.Count(content, oldText)
		if count == 0 {
			return "", 0, false
		}
		if int64(getFileLineBytes(content, newline))+int64(count)*int64(getFileLineBytes(newText, newline)-getFileLineBytes(oldText, newline)) > int64(maxBytes) {
			return "", count, true
		}
		return strings.ReplaceAll(content, oldText, newText), count, false
	}
	// 2. 检查匹配边缘；只换一处时，从命中后的下一字节继续找重叠命中。
	var updated strings.Builder
	count, written := 0, 0
	tooLarge := false
	for cursor := 0; cursor < len(content); {
		index := strings.Index(content[cursor:], oldText)
		if index < 0 {
			break
		}
		start := cursor + index
		end := start + len(oldText)
		cursor = start + 1
		if protectCRLF && (start > 0 && content[start-1] == '\r' && content[start] == '\n' || end < len(content) && content[end-1] == '\r' && content[end] == '\n') {
			continue
		}
		count++
		if replaceAll {
			cursor = end
		} else if count > 1 {
			continue
		}
		tooLarge = tooLarge || updated.Len()+start-written+len(newText) > maxBytes
		if !tooLarge {
			updated.WriteString(content[written:start])
			updated.WriteString(newText)
		}
		written = end
	}
	// 3. 确认命中数和结果大小后返回全文。
	if count == 0 || count > 1 && !replaceAll {
		return "", count, false
	}
	if tooLarge || int64(getFileLineBytes(content, newline))+int64(count)*int64(getFileLineBytes(newText, newline)-getFileLineBytes(oldText, newline)) > int64(maxBytes) {
		return "", count, true
	}
	updated.WriteString(content[written:])
	return updated.String(), count, false
}

// replaceFileTextLines 按完整行匹配替换，记录实际命中数。
func replaceFileTextLines(content, oldText, newText, newline string, maxBytes int, replaceAll, shiftIndent bool) (string, int, bool) {
	// 1. 拆分原文块，记录最后一行是否必须包含换行。
	oldBlock, needsNewline := strings.CutSuffix(oldText, "\n")
	oldLines := strings.Split(oldBlock, "\n")
	for index, line := range oldLines {
		oldLines[index] = strings.TrimRight(line, " \t")
	}
	// 2. 从行首逐个比对；全部替换时才跳过已匹配的区间。
	var updated strings.Builder
	count, written := 0, 0
	tooLarge := false
	for start := 0; start < len(content); {
		end, removeIndent, addIndent, found := matchFileTextLines(content[start:], oldLines, needsNewline, shiftIndent)
		if !found {
			_, line, _ := strings.Cut(content[start:], "\n")
			start = len(content) - len(line)
			continue
		}
		end += start
		count++
		if !tooLarge && (replaceAll || count == 1) {
			unchanged := content[written:start]
			remaining := maxBytes - updated.Len() - getFileLineBytes(unchanged, newline)
			replacement := newText
			if removeIndent != "" || addIndent != "" {
				replacement, tooLarge = shiftFileTextIndent(newText, removeIndent, addIndent, remaining)
			}
			tooLarge = tooLarge || getFileLineBytes(replacement, newline) > remaining
			if !tooLarge {
				updated.WriteString(restoreFileLineEnding(unchanged, newline))
				updated.WriteString(restoreFileLineEnding(replacement, newline))
			}
		}
		written = end
		if !replaceAll {
			_, nextLine, _ := strings.Cut(content[start:], "\n")
			start = len(content) - len(nextLine)
			continue
		}
		start = end
		if !needsNewline && start < len(content) {
			start++
		}
	}
	// 3. 无命中、多处歧义或超限时不返回替换后的内容。
	if count == 0 || count > 1 && !replaceAll {
		return "", count, false
	}
	tail := content[written:]
	if tooLarge || updated.Len()+getFileLineBytes(tail, newline) > maxBytes {
		return "", count, true
	}
	updated.WriteString(restoreFileLineEnding(tail, newline))
	return updated.String(), count, false
}

// matchFileTextLines 比对一个完整行块，返回结束偏移、缩进前缀和是否命中。
func matchFileTextLines(content string, oldLines []string, needsNewline, shiftIndent bool) (int, string, string, bool) {
	// 1. 逐行比较去除行尾空白后的文本；第一条非空行确定整块的缩进平移量。
	var removeIndent, addIndent string
	indentKnown := false
	rest := content
	for index, oldLine := range oldLines {
		if rest == "" {
			return 0, "", "", false
		}
		rawLine, next, hasNewline := strings.Cut(rest, "\n")
		line := strings.TrimRight(rawLine, " \t")
		if shiftIndent && oldLine != "" && line != "" {
			if !indentKnown {
				oldIndent := oldLine[:len(oldLine)-len(strings.TrimLeft(oldLine, " \t"))]
				newIndent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
				// 2. 保留两边相同的缩进后缀，只替换不同的前缀。
				for oldIndent != "" && newIndent != "" && oldIndent[len(oldIndent)-1] == newIndent[len(newIndent)-1] {
					oldIndent = oldIndent[:len(oldIndent)-1]
					newIndent = newIndent[:len(newIndent)-1]
				}
				removeIndent, addIndent, indentKnown = oldIndent, newIndent, true
			}
			if !strings.HasPrefix(oldLine, removeIndent) || !strings.HasPrefix(line, addIndent) {
				return 0, "", "", false
			}
			oldLine, line = oldLine[len(removeIndent):], line[len(addIndent):]
		}
		if oldLine != line || (!hasNewline && (needsNewline || index < len(oldLines)-1)) {
			return 0, "", "", false
		}
		if index == len(oldLines)-1 {
			end := len(content) - len(rest) + len(rawLine)
			if needsNewline {
				end++
			}
			return end, removeIndent, addIndent, true
		}
		rest = next
	}
	return 0, "", "", false
}

// shiftFileTextIndent 按命中位置的缩进平移新文本。
func shiftFileTextIndent(content, removeIndent, addIndent string, maxBytes int) (string, bool) {
	// 1. 保留空白行，对每个非空行替换缩进前缀。
	var shifted strings.Builder
	for line := range strings.SplitAfterSeq(content, "\n") {
		if strings.Trim(line, " \t\n") != "" {
			removed := 0
			for removed < len(removeIndent) && line[removed] == removeIndent[removed] {
				removed++
			}
			line = line[removed:]
			if shifted.Len()+len(addIndent)+len(line) > maxBytes {
				return "", true
			}
			shifted.WriteString(addIndent)
		} else if shifted.Len()+len(line) > maxBytes {
			return "", true
		}
		shifted.WriteString(line)
	}
	return shifted.String(), false
}
