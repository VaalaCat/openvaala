package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/executor/tools"
)

// toolCallRow 按工具身份挂载标题，参数、状态和详情跟随最新记录。
func (d *Desktop) toolCallRow(tab *sessionTab, read func() toolCallRow) {
	// 1. 同一调用的参数、结果和运行状态不替换卡片。
	ui.DynamicOn(func() [2]string {
		row := read()
		if row.view.Item == nil || row.view.Item.ToolCall == nil {
			return [2]string{}
		}
		call := row.view.Item.ToolCall
		return [2]string{call.CallID, normalizeToolName(call.Name)}
	}, func(identity [2]string) {
		if identity != ([2]string{}) {
			d.toolCard(tab, identity[1], "tool-"+identity[0], read)
		}
	})
}

// toolView 绘制没有独立行订阅的工具调用。
func (d *Desktop) toolView(tab *sessionTab, call *defs.ToolCall, result *defs.ToolResult, view viewItem) {
	// 1. 直接绘制和列表绘制共用工具卡。
	if view.Item.ToolCall != call {
		item := *view.Item
		item.ToolCall = call
		view.Item = &item
	}
	d.toolCard(tab, normalizeToolName(call.Name), "tool-"+call.CallID, func() toolCallRow {
		return toolCallRow{view: view, result: result, running: d.isProcessTurnRunning(tab, view.Item.TurnID)}
	})
}

// toolCard 把工具调用画成稳定的 ActivityCard，结果更新只刷新状态与详情。
func (d *Desktop) toolCard(tab *sessionTab, name, key string, read func() toolCallRow) {
	// 1. 标题和摘要直接订阅调用，详情只在展开后读取。
	t := kit.GetTheme()
	inDetailsSheet := ui.Untrack(read).view.processDetailsSheet
	readerHeight := float32(320)
	if inDetailsSheet {
		readerHeight = kit.ActivityDetailsReaderHeight()
	}
	outputView := func(title, copyLabel, text string, embedded bool) {
		kit.ANSIOutput(text, kit.ANSIOutputOpt{Title: title, CopyLabel: copyLabel, Plain: true, Embedded: embedded, MaxHeight: readerHeight, TitleUI: inDetailsSheet, TabSize: 8})
	}
	commandField, commandTitle, copyCommand := "command", "run.command", "copy.command"
	if name == executor.CodeExecToolName {
		commandField, commandTitle, copyCommand = "code", "tool.script", "tool.copy.script"
	}
	root := ui.Column().Key(key).Style(style.MinWidth(0))
	readArguments := func() string {
		view := read().view
		if view.toolArgumentsChanged != nil {
			view.toolArgumentsChanged.Get()
		}
		return view.Item.ToolCall.Arguments
	}
	opt := kit.ActivityCardOpt{Icon: getToolIcon(name), DynamicStatus: func() kit.ActivityStatus {
		row := read()
		if row.view.Item == nil || row.view.Item.ToolCall == nil {
			return ""
		}
		return getToolStatus(name, row.view.Item.ToolCall.Status, row.result, row.running)
	}}
	opt.Action = func() (string, []kit.ActivityPart) {
		row := read()
		if row.view.Item == nil || row.view.Item.ToolCall == nil {
			return "", nil
		}
		readArguments()
		return d.getToolAction(tab, row.view.Item.ToolCall, false)
	}
	// 2. 路径与展开按钮并列，详情与标题共用同一批文件位置。
	switch name {
	case "copy_file":
		progressEvent := tab.getToolProgress(ui.Untrack(read).view.Item.ToolCall.CallID)
		copyArguments := ui.NewMemoFunc(func() map[string]any {
			var args map[string]any
			_ = json.Unmarshal([]byte(readArguments()), &args)
			return args
		}, nil)
		opt.Action = nil
		opt.Title = d.t("process.actions.copy_file")
		progress := ui.NewMemo(func() kit.ActivityProgress {
			if opt.DynamicStatus() != kit.ActivityRunning {
				return kit.ActivityProgress{}
			}
			var counts struct{ Bytes, Total int64 }
			if json.Unmarshal([]byte(progressEvent.Get()), &counts) != nil || counts.Total <= 0 {
				return kit.ActivityProgress{}
			}
			unit, divisor := "B", float64(1)
			switch {
			case counts.Total >= 1<<40:
				unit, divisor = "TB", 1<<40
			case counts.Total >= 1<<30:
				unit, divisor = "GB", 1<<30
			case counts.Total >= 1<<20:
				unit, divisor = "MB", 1<<20
			case counts.Total >= 1<<10:
				unit, divisor = "KB", 1<<10
			}
			bytes := min(max(counts.Bytes, 0), counts.Total)
			total := float64(counts.Total) / divisor
			format := "%.1f"
			if total >= 100 || divisor == 1 {
				format = "%.0f"
			}
			maxValue := fmt.Sprintf(format, total)
			withUnit := maxValue + " " + unit
			return kit.ActivityProgress{Label: opt.Title, Text: fmt.Sprintf(d.t("tool.copyFile.progress"), fmt.Sprintf(format, float64(bytes)/divisor), withUnit), Widest: fmt.Sprintf(d.t("tool.copyFile.progress"), maxValue, withUnit), Fraction: float32(float64(bytes) / float64(counts.Total))}
		})
		opt.DeterminateProgress = func() bool { return progress.Get().Widest != "" }
		opt.Extra = func() {
			path := func() string {
				args := copyArguments.Get()
				targetID := stringField(args, "executor")
				if result := read().result; result != nil && result.Executor != "" {
					targetID = result.Executor
				}
				defaultID, _ := getWorkLocation(tab.workspace.record)
				return getCopyFileRoute(args, targetID, defaultID)
			}
			status := func() string {
				row := read()
				if row.result == nil || opt.DynamicStatus() != "" {
					return ""
				}
				var result struct{ Bytes int64 }
				if json.Unmarshal(unpackToolResultContent(name, row.result.Content), &result) != nil {
					return ""
				}
				return attachmentSize(result.Bytes)
			}
			kit.ActivityPathPreview(path, status, progress.Get)
		}

	case "read_file", "edit_file", "write_file", "apply_patch":
		opt.Extra = func() {
			ui.Dynamic(func() {
				row := read()
				if row.view.Item == nil || row.view.Item.ToolCall == nil {
					return
				}
				readArguments()
				paths, drawPath := d.toolResultPaths(tab, name, row)
				if len(paths) == 0 {
					_, parts := d.getToolAction(tab, row.view.Item.ToolCall, false)
					for _, part := range parts {
						role := kit.TextUI
						if part.Code {
							role = kit.TextCode
						}
						t.TextRole(ui.Text(part.Text).Style(style.SingleLine(true), style.Shrink(1), style.MinWidth(0), style.Ellipsis("…")), role).Style(style.TextColor(t.Colors.TextSecondary))
					}
					return
				}
				for i := range paths {
					if i > 0 {
						ui.Text(", ").Style(style.TextColor(t.Colors.TextSecondary))
					}
					drawPath(i, true)
				}
			})
		}
	}
	root.Children(func() {
		streaming := func() bool {
			row := read()
			return row.view.Item != nil && row.view.Item.ToolCall != nil && row.view.Streaming && row.view.Item.ToolCall.Status == ""
		}
		complete := func(render func(toolCallRow)) {
			ui.Show(func() bool { return !streaming() || json.Valid([]byte(readArguments())) }, func() {
				ui.DynamicOn(read, func(row toolCallRow) {
					if row.view.Item != nil && row.view.Item.ToolCall != nil {
						render(row)
					}
				})
			})
		}

		argumentsLabel := d.t("full.arguments")
		arguments := func(embedded bool) {
			title := argumentsLabel
			if embedded {
				title = ""
			}
			ui.DynamicOn(streaming, func(generating bool) {
				d.jsonView("full-arguments", title, readArguments, kit.JSONOpt{Streaming: generating, Embedded: embedded, MaxHeight: readerHeight})
			})
		}
		drawDetails := func(embedded bool) { d.toolResultBody(tab, name, read, readerHeight, embedded, inDetailsSheet) }
		tool := &kit.ActivityTool{
			Output:         func() { drawDetails(true) },
			ArgumentsLabel: argumentsLabel,
			Arguments:      func() { arguments(true) },
		}
		if name == "bash" || name == executor.CodeExecToolName || name == "write_stdin" {
			tool.Command = func() {
				complete(func(row toolCallRow) {
					var args map[string]any
					_ = json.Unmarshal([]byte(row.view.Item.ToolCall.Arguments), &args)
					if name != "write_stdin" {
						outputView(d.t(commandTitle), d.t(copyCommand), stringField(args, commandField), true)
					} else {
						outputView(d.t("input"), d.t("copy.output"), stringField(args, "chars"), true)
					}
				})
			}
		}
		opt.Tool = tool
		d.activityItem(tab, key, ui.Untrack(read).view, opt, func() {
			drawDetails(false)
			arguments(false)
		})
	})
}

// toolResultPaths 复用工具标题和结果里的文件链接。
func (d *Desktop) toolResultPaths(tab *sessionTab, name string, row toolCallRow) ([]defs.FileLocation, func(int, bool)) {
	t := kit.GetTheme()

	filePaths, requestedExecutor := getToolFilePaths(name, row.view.Item.ToolCall.Arguments, row.result)
	paths := make([]defs.FileLocation, len(filePaths))
	for i, file := range filePaths {
		if file.openable {
			paths[i] = tab.getToolFileLocation(row.view.Item.TurnID, name, requestedExecutor, row.result, file.path)
		}
	}
	return paths, func(i int, short bool) {
		f, loc := filePaths[i], paths[i]
		label := f.path
		if short {
			label = shortToolPath(label)
		}
		if loc.Path == "" {
			t.TextRole(ui.Text(label).Style(style.SingleLine(true), style.Shrink(1), style.MinWidth(0)), kit.TextCode).Style(style.TextColor(t.Colors.TextSecondary))
			return
		}
		link := kit.LinkWithSuffix(label, tab.workspace.executorSuffix(loc.ExecutorID), kit.TextCode).Style(style.AlignSelf(style.Start), style.Shrink(1), style.MinWidth(0), style.Cursor(style.CursorPointer)).Label(f.path)
		link.OnClick(func() {
			tab.processDetailsOpen.Set(false)
			pane, _ := tab.workspace.getSessionPane(tab.sessionID)
			d.openWorkspaceFile(tab.workspace, pane, loc, nil)
		})
	}
}

// toolResultBody 在普通工具详情和轨迹中绘制同一份结果，不加外层卡片。
func (d *Desktop) toolResultBody(tab *sessionTab, name string, read func() toolCallRow, readerHeight float32, embedded, inDetailsSheet bool) {
	t := kit.GetTheme()
	readArguments := func() string {
		v := read().view
		if v.toolArgumentsChanged != nil {
			v.toolArgumentsChanged.Get()
		}
		return v.Item.ToolCall.Arguments
	}
	outputView := func(title, copyLabel, text string, embedded bool) {
		kit.ANSIOutput(text, kit.ANSIOutputOpt{Title: title, CopyLabel: copyLabel, Plain: true, Embedded: embedded, MaxHeight: readerHeight, TitleUI: inDetailsSheet, TabSize: 8})
	}
	commandField, commandTitle, copyCommand := "command", "run.command", "copy.command"
	if name == executor.CodeExecToolName {
		commandField, commandTitle, copyCommand = "code", "tool.script", "tool.copy.script"
	}
	// 仅在有值时绘制事实行。
	showFacts := func(facts []kit.Fact) {
		if len(facts) > 0 {
			kit.Facts(facts...)
		}
	}
	func() {
		resultNotice := func(result *defs.ToolResult) {
			if result != nil && result.Notice != "" {
				t.TextRole(ui.Text(result.Notice).Selectable(), kit.TextCaption).Style(style.TextColor(t.Colors.TextSecondary))
			}
		}
		resultTail := func(result *defs.ToolResult, raw json.RawMessage, displayed, embedded bool) {
			if result == nil {
				return
			}
			isEmptyErrorResult := result.Error != nil && bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
			if !displayed && len(raw) != 0 && !isEmptyErrorResult {
				d.jsonView("result", d.t("result"), raw, kit.JSONOpt{Embedded: embedded, MaxHeight: readerHeight})
			}
			if result.Error != nil && !isToolResultInterrupted(result) {
				kit.FieldMessage(kit.MessageError, result.Error.Message).Selectable()
			}
			if result.Truncated {
				d.warningView(d.t("tool.result.truncated"))
			}
			d.messageImageStrip(tab, func() []*defs.ImageContent { return result.Images })
		}
		detail := func(row toolCallRow, embedded bool) {
			// 3. 展开后解析完整参数与结果。
			view, result := row.view, row.result
			call := view.Item.ToolCall
			paths, drawPath := d.toolResultPaths(tab, name, row)
			var args, content map[string]any
			var resultContent json.RawMessage
			var historyJSON json.RawMessage
			var sessionStatus []json.RawMessage
			if name != "copy_file" {
				decoder := json.NewDecoder(strings.NewReader(call.Arguments))
				decoder.UseNumber()
				if decoder.Decode(&args) != nil {
					args = nil
				}
			}
			if result != nil {
				resultContent = unpackToolResultContent(name, result.Content)
				decoder := json.NewDecoder(bytes.NewReader(resultContent))
				decoder.UseNumber()
				if decoder.Decode(&content) != nil {
					content = nil
				}
				switch name {
				case "read_session_history":
					var raw struct {
						Items json.RawMessage `json:"items"`
					}
					_ = json.Unmarshal(resultContent, &raw)
					historyJSON = raw.Items
				case "list_agents":
					var raw struct {
						Sessions []struct {
							Status json.RawMessage `json:"status"`
						} `json:"sessions"`
					}
					if json.Unmarshal(resultContent, &raw) == nil {
						for _, session := range raw.Sessions {
							sessionStatus = append(sessionStatus, session.Status)
						}
					}
				}
			}
			// 3. 显示专用详情，无法识别的结果保留在通用阅读器里。
			resultDisplayed := false
			isDisconnected := false
			switch name {
			case "list_commands":
				commands, _ := content["commands"].([]any)
				isDisconnected = slices.ContainsFunc(commands, func(entry any) bool {
					command, _ := entry.(map[string]any)
					return stringField(command, "status") == "disconnected"
				})
			}
			if isDisconnected {
				d.warningView(d.t("tool.command.disconnected"))
			}
			resultNotice(result)
			switch name {
			case "list_commands":
				if commands, ok := content["commands"].([]any); ok {
					resultDisplayed = len(commands) == 0
					for _, entry := range commands {
						command, ok := entry.(map[string]any)
						if !ok {
							continue
						}
						resultDisplayed = true
						ui.Column().Key(stringField(command, "command_id")).Style(style.Gap(t.Space(1))).Children(func() {
							ui.Row().Style(style.Gap(t.Space(2)), style.Align(style.Baseline)).Children(func() {
								t.TextRole(ui.Text(stringField(command, "command_id")), kit.TextCode).Style(style.TextColor(t.Colors.TextSecondary))
								status := stringField(command, "status")
								if status != "disconnected" {
									t.TextRole(ui.Text(status), kit.TextUI).Style(style.TextColor(t.Colors.TextSecondary))
								}
							})
							t.TextRole(ui.Text(stringField(command, "command")).Style(style.MinWidth(0)).Selectable(), kit.TextCode)
							showFacts(getFacts(command, "cwd", "exit_code", "stop_reason", "interactive"))
						})
					}
				}
			case "read_file":
				fileContent, hasContent := content["content"].(string)
				drawTitle := func() {
					if len(paths) > 0 {
						drawPath(0, false)
					} else {
						path := ui.Text(stringField(args, "path")).Style(style.MinWidth(0)).Selectable()
						if embedded && hasContent {
							path.Style(style.SingleLine(true), style.Shrink(1), style.Ellipsis("…"))
						}
						t.TextRole(path, kit.TextCode)
					}
				}
				if embedded && hasContent {
					kit.ANSIOutput(fileContent, kit.ANSIOutputOpt{TitleView: drawTitle, CopyLabel: d.t("copy.output"), Plain: true, Embedded: true, MaxHeight: readerHeight})
				} else {
					drawTitle()
					if hasContent {
						outputView(d.t("file.content"), d.t("copy.output"), fileContent, embedded)
					}
				}
				resultDisplayed = hasContent
				facts := getFacts(content, "offset", "next_offset", "size", "eof")
				showFacts(facts)
				resultDisplayed = resultDisplayed || len(facts) > 0 || stringField(content, "mime_type") != ""
				if content["truncated"] == true {
					text, _ := content["content"].(string)
					d.warningView(fmt.Sprintf(d.t("output.truncated.lines"), countOutputLines(text)))
				}
			case "apply_patch":
				for i := range paths {
					if embedded && len(paths) == 1 {
						break
					}
					drawPath(i, false)
				}
				patch := stringField(args, "patch")
				d.diffView(patch, embedded, readerHeight)
				switch stringField(content, "outcome") {
				case "applied":
					resultDisplayed = true
				case "partially_applied":
					resultDisplayed = true
					d.warningView(d.t("partially.applied"))
					d.jsonView("applied-files", d.t("applied.files.and.error"), resultContent, kit.JSONOpt{Embedded: embedded, MaxHeight: readerHeight})
				}
			case "spawn_agent":
				markdown := d.messageMarkdownOptions(tab, view.Item.ID, false)
				markdown.Embedded = embedded
				kit.Markdown(stringField(args, "message"), markdown)
				showFacts(getFacts(args, "agent_name", "model", "reasoning_effort", "fork_turns"))
				sessionID := stringField(content, "session_id")
				resultDisplayed = sessionID != ""
				for _, info := range tab.workspace.sessionInfos {
					if info.Session.ParentCallID == call.CallID {
						sessionID = string(info.Session.ID)
					}
				}
				d.sessionLink(tab, defs.SessionID(sessionID)).Style(style.AlignSelf(style.Start))
			case "send_message":
				d.sessionLink(tab, defs.SessionID(stringField(args, "session_id"))).Style(style.AlignSelf(style.Start))
				markdown := d.messageMarkdownOptions(tab, view.Item.ID, false)
				markdown.Embedded = embedded
				kit.Markdown(stringField(args, "message"), markdown)
				showFacts(getFacts(args, "mode", "model"))
				if status := stringField(content, "status"); status != "" {
					ui.Text(status)
					resultDisplayed = true
				}
			case "wait_agent":
				if reason := stringField(content, "reason"); reason != "" {
					ui.Text(reason)
					resultDisplayed = true
				}
				markdown := d.messageMarkdownOptions(tab, view.Item.ID, false)
				markdown.Embedded = embedded
				if messages, _ := content["messages"].([]any); len(messages) > 0 {
					for _, message := range messages {
						fields, _ := message.(map[string]any)
						if len(fields) == 0 {
							continue
						}
						d.sessionLink(tab, defs.SessionID(stringField(fields, "from"))).Style(style.AlignSelf(style.Start))
						showFacts(getFacts(fields, "task_name", "status"))
						kit.Markdown(stringField(fields, "text"), markdown)
						resultDisplayed = true
					}
				} else {
					if from, ok := content["from"].([]any); ok {
						for _, id := range from {
							if value, ok := id.(string); ok && value != "" {
								d.sessionLink(tab, defs.SessionID(value)).Style(style.AlignSelf(style.Start))
								resultDisplayed = true
							}
						}
					}
					if text := stringField(content, "text"); text != "" {
						kit.Markdown(text, markdown)
						resultDisplayed = true
					}
				}
				if hint := stringField(content, "hint"); hint != "" {
					kit.InlineHint(hint, false)
					resultDisplayed = true
				}
				if detached := stringField(content, "detached_session_id"); detached != "" {
					d.sessionLink(tab, defs.SessionID(detached)).Style(style.AlignSelf(style.Start))
					resultDisplayed = true
				}
				if facts := getFacts(content, "detached_conversation_id"); len(facts) != 0 {
					showFacts(facts)
					resultDisplayed = true
				}
			case "interrupt_agent":
				d.sessionLink(tab, defs.SessionID(stringField(args, "session_id"))).Style(style.AlignSelf(style.Start))
				if status := stringField(content, "status"); status != "" {
					ui.Text(status)
					resultDisplayed = true
				}
			case "list_agents":
				if sessions, ok := content["sessions"].([]any); ok {
					resultDisplayed = true
					for index, entry := range sessions {
						value, _ := entry.(map[string]any)
						sessionValue, _ := value["session"].(map[string]any)
						d.sessionLink(tab, defs.SessionID(stringField(sessionValue, "id"))).Style(style.AlignSelf(style.Start))
						if index < len(sessionStatus) {
							d.jsonView("session-"+stringField(sessionValue, "id"), stringField(sessionValue, "task_name"), sessionStatus[index], kit.JSONOpt{Embedded: embedded, MaxHeight: readerHeight})
						}
					}
				}
			case "read_session_history":
				d.sessionLink(tab, defs.SessionID(stringField(args, "session_id"))).Style(style.AlignSelf(style.Start))
				if historyJSON != nil {
					d.jsonView("history", d.t("history"), historyJSON, kit.JSONOpt{Embedded: embedded, MaxHeight: readerHeight})
					resultDisplayed = true
				}
			}
			resultTail(result, resultContent, resultDisplayed, embedded)
		}
		// 命令状态前后分开刷新；同一个 ANSI 阅读器从实时进度接到最终文本。
		commandDetail := func(embedded bool) {
			type commandResult struct {
				result  *defs.ToolResult
				raw     json.RawMessage
				content map[string]any
			}
			result := ui.NewMemoFunc(func() *defs.ToolResult { return read().result }, nil)
			decoded := ui.NewMemo(func() *commandResult {
				r := &commandResult{result: result.Get()}
				if r.result != nil {
					r.raw = unpackToolResultContent(name, r.result.Content)
					decoder := json.NewDecoder(bytes.NewReader(r.raw))
					decoder.UseNumber()
					if decoder.Decode(&r.content) != nil {
						r.content = nil
					}
				}
				return r
			})
			progress := tab.getToolProgress(ui.Untrack(read).view.Item.ToolCall.CallID)
			output := ui.NewMemoFunc(func() string {
				r := decoded.Get()
				if r.result == nil {
					return progress.Get()
				}
				return stringField(r.content, "output")
			}, nil)
			ui.Dynamic(func() {
				r := decoded.Get()
				var args map[string]any
				_ = json.Unmarshal([]byte(readArguments()), &args)
				disconnected := stringField(r.content, "status") == "disconnected"
				if disconnected {
					d.warningView(d.t("tool.command.disconnected"))
				}
				resultNotice(r.result)
				if !embedded {
					switch name {
					case "bash", executor.CodeExecToolName:
						outputView(d.t(commandTitle), d.t(copyCommand), stringField(args, commandField), false)
					case "write_stdin":
						outputView(d.t("input"), d.t("copy.output"), stringField(args, "chars"), false)
					}
				}
				facts := getFacts(r.content, "command_id", "status", "exit_code", "stop_reason", "written_bytes", "next_cursor")
				if disconnected {
					facts = getFacts(r.content, "command_id", "written_bytes", "next_cursor")
				}
				showFacts(append(getFacts(args, "cwd"), facts...))
				if failure := stringField(r.content, "error"); failure != "" && !isToolResultInterrupted(r.result) {
					kit.FieldMessage(kit.MessageError, failure).Selectable()
				}
			})
			ui.Show(func() bool { return output.Get() != "" }, func() {
				kit.ANSIOutput(output, kit.ANSIOutputOpt{Title: d.t("output"), CopyLabel: d.t("copy.output"), Embedded: embedded, MaxHeight: readerHeight, FollowEnd: ui.Untrack(result.Get) == nil, TitleUI: inDetailsSheet})
			})
			ui.DynamicOn(decoded.Get, func(r *commandResult) {
				_, hasOutput := r.content["output"].(string)
				displayed := hasOutput || stringField(r.content, "error") != "" || len(getFacts(r.content, "command_id", "status", "exit_code", "stop_reason", "written_bytes", "next_cursor")) != 0
				if r.content["has_more"] == true || r.content["truncated"] == true {
					displayed = true
					d.warningView(fmt.Sprintf(d.t("output.truncated.lines"), countOutputLines(stringField(r.content, "output"))))
				}
				resultTail(r.result, r.raw, displayed, embedded)
			})
		}
		// 4. 原始 JSON 逐段追加，专用内容只在参数完整时切换。
		streaming := func() bool {
			row := read()
			return row.view.Item != nil && row.view.Item.ToolCall != nil && row.view.Streaming && row.view.Item.ToolCall.Status == ""
		}
		switch name {
		case "bash", executor.CodeExecToolName, "read_command_output", "write_stdin", "stop_command":
			ui.Show(func() bool { return !streaming() || json.Valid([]byte(readArguments())) }, func() { commandDetail(embedded) })
		default:
			ui.Show(func() bool { return !streaming() || json.Valid([]byte(readArguments())) }, func() {
				ui.DynamicOn(read, func(row toolCallRow) {
					if row.view.Item != nil && row.view.Item.ToolCall != nil {
						detail(row, embedded)
					}
				})
			})
		}
	}()
}

// getProcessGroupImages 按过程步骤顺序收集工具结果图片。
func getProcessGroupImages(indexes []int, items []viewItem, results map[string]*defs.ToolResult) []*defs.ImageContent {
	// 1. 从配对结果或单独显示的结果取图。
	var images []*defs.ImageContent
	for _, index := range indexes {
		item := items[index].Item
		result := item.ToolResult
		if item.ToolCall != nil {
			result = results[item.ToolCall.CallID]
		}
		if result != nil {
			for _, image := range result.Images {
				if image != nil {
					images = append(images, image)
				}
			}
		}
	}
	return images
}

// getToolActivityStatus 从过程组保留的原始调用读取状态。
func getToolActivityStatus(call *defs.ToolCall, result *defs.ToolResult, turnRunning bool) kit.ActivityStatus {
	// 1. 归一化调用名，再按工具类型读取状态。
	return getToolStatus(normalizeToolName(call.Name), call.Status, result, turnRunning)
}

// getToolStatus 按内置工具名、调用进度和结果计算工具状态。
func getToolStatus(name string, callStatus defs.ToolCallStatus, result *defs.ToolResult, turnRunning bool) kit.ActivityStatus {
	if isToolResultInterrupted(result) {
		return kit.ActivityInterrupted
	}
	// 1. 有结果时按工具返回的内容判定成功或失败。
	if result != nil {
		if isToolFailed(name, result) {
			return kit.ActivityFailed
		}
		return ""
	}
	// 2. 无结果时区分被中断与仍在执行。
	if callStatus == defs.ToolCallInterrupted {
		return kit.ActivityInterrupted
	}
	if !turnRunning {
		return kit.ActivityInterrupted
	}
	return kit.ActivityRunning
}

// isProcessTurnRunning 这一步所在的 Turn 是否仍在运行？
func (d *Desktop) isProcessTurnRunning(tab *sessionTab, id defs.TurnID) bool {
	return tab.turns[id].Status == defs.TurnStatusRunning || id != "" && tab.getRunningTurnID() == id
}

// getToolProgress 取得本会话中一次工具调用的实时输出。
func (tab *sessionTab) getToolProgress(callID string) *ui.Signal[string] {
	// 1. 首次展开或收到输出时创建，后续沿用同一个信号。
	if tab.toolProgress == nil {
		tab.toolProgress = make(map[string]*ui.Signal[string])
	}
	if tab.toolProgress[callID] == nil {
		tab.toolProgress[callID] = ui.NewSignal("")
	}
	return tab.toolProgress[callID]
}

// applyToolProgress 更新复制进度或追加命令输出。
func (tab *sessionTab) applyToolProgress(event *runtimeclient.ToolProgress) {
	// 1. 复制进度只保留最新一段。
	progress := tab.getToolProgress(event.Progress.CallID)
	if event.Progress.Stream == executor.ExecutionStreamTypeFileCopy {
		progress.Set(string(event.Progress.Content))
		return
	}
	// 2. 命令输出解码后追加。
	var output string
	if json.Unmarshal(event.Progress.Content, &output) != nil {
		output = string(event.Progress.Content)
	}
	progress.Set(progress.Peek() + output)
}

func stringField(value map[string]any, key string) string {
	result, _ := value[key].(string)
	return result
}

// unpackToolResultContent 读取已登记工具的 MCP 文本结果，原样保留其他结果。
func unpackToolResultContent(name string, content json.RawMessage) json.RawMessage {
	// 1. 从文本数组、MCP 结果或 ACP 文本块提取正文。
	if toolIcons[name] == nil {
		return content
	}
	type textBlock struct {
		Type    string
		Text    *string
		Content *textBlock
	}
	var text string
	var blocks []textBlock
	raw := bytes.TrimSpace(content)
	if len(raw) == 0 {
		return content
	}
	switch raw[0] {
	case '"':
		if json.Unmarshal(raw, &text) != nil {
			return content
		}
	case '[':
		_ = json.Unmarshal(raw, &blocks)
	case '{':
		var result struct{ Content []textBlock }
		if json.Unmarshal(raw, &result) == nil {
			blocks = result.Content
		}
	}
	if raw[0] != '"' {
		if len(blocks) == 0 {
			return content
		}
		texts := make([]string, 0, len(blocks))
		for _, block := range blocks {
			if block.Type == "content" && block.Content != nil {
				block = *block.Content
			}
			if block.Type != "text" || block.Text == nil {
				return content
			}
			texts = append(texts, *block.Text)
		}
		text = strings.Join(texts, "\n")
	}
	// 2. 结构化工具使用内层 JSON，纯文本工具保留正文。
	if name != "terminal_capture" && name != "get_skill" {
		if body := bytes.TrimSpace([]byte(text)); len(body) > 0 && (body[0] == '{' || body[0] == '[') && json.Valid(body) {
			return body
		}
	}
	if raw[0] == '"' {
		return content
	}
	body, _ := json.Marshal(text)
	return body
}

// isToolResultInterrupted 结果是中断或恢复后无法确认吗？
func isToolResultInterrupted(result *defs.ToolResult) bool {
	return result != nil && (result.Error != nil && result.Error.Code == "canceled" || result.IsOutcomeUnknown())
}

// isToolFailed 工具错误或命令非零退出是否构成失败？
func isToolFailed(name string, result *defs.ToolResult) bool {
	// 1. 命令主动 stopped 与失败退出区分，其他工具使用实际 ToolError。
	if result.Error != nil {
		return !isToolResultInterrupted(result)
	}
	if name != "bash" && name != executor.CodeExecToolName && name != "read_command_output" && name != "stop_command" {
		return false
	}
	var command struct {
		Status     string `json:"status"`
		ExitCode   *int   `json:"exit_code"`
		StopReason string `json:"stop_reason"`
	}
	if json.Unmarshal(unpackToolResultContent(name, result.Content), &command) != nil {
		return false
	}
	return command.Status == "failed" || command.ExitCode != nil && *command.ExitCode != 0 && command.StopReason != "stopped"
}
func patchSummary(patch string) string {
	parts := []string{}
	added, deleted := 0, 0
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "*** Add File: ") || strings.HasPrefix(line, "*** Update File: ") || strings.HasPrefix(line, "*** Delete File: ") {
			parts = append(parts, strings.TrimPrefix(line, "*** "))
		} else if strings.HasPrefix(line, "+") {
			added++
		} else if strings.HasPrefix(line, "-") {
			deleted++
		}
	}
	return strings.Join(parts, ", ") + fmt.Sprintf(" +%d −%d", added, deleted)
}

// diffView 将工具补丁转换为真实片段行，不把 @@ 上下文猜成完整文件行号。
func (d *Desktop) diffView(patch string, embedded bool, readerHeight float32) {
	// 1. 原文变化时重新解析行种类和摘要，复制保留原始补丁文本。
	root := ui.Column()
	summary := patchSummary(patch)
	rawLines := strings.Split(patch, "\n")
	lines := make([]kit.PatchLine, 0, len(rawLines))
	single := strings.Count(patch, "*** Update File: ") == 1 && !strings.Contains(patch, "*** Add File:") && !strings.Contains(patch, "*** Delete File:")
	for _, text := range rawLines {
		if embedded && (text == "*** End Patch" || single && strings.HasPrefix(text, "*** Update File: ")) {
			if file, ok := strings.CutPrefix(text, "*** Update File: "); ok {
				summary = file
			}
			continue
		}
		line := kit.PatchLine{Kind: kit.PatchContext, Text: text}
		switch {
		case strings.HasPrefix(text, "***") || strings.HasPrefix(text, "@@"):
			line.Kind = kit.PatchHeader
		case strings.HasPrefix(text, "+"):
			line.Kind = kit.PatchAdded
			line.Text = text[1:]
		case strings.HasPrefix(text, "-"):
			line.Kind = kit.PatchDeleted
			line.Text = text[1:]
		case strings.HasPrefix(text, " "):
			line.Text = text[1:]
		}
		lines = append(lines, line)
	}

	root.Children(func() {
		kit.PatchLines(lines, kit.PatchOpt{Title: summary, CopyLabel: d.t("copy.patch"), Source: patch, Embedded: embedded, MaxHeight: max(360, readerHeight)})
	})
}

// toolIcons 登记内置工具和工具卡图标。
var toolIcons = map[string]*ui.SVG{
	"bash":                    kit.IconTerminal,
	executor.CodeExecToolName: kit.IconTerminal,
	"read_command_output":     kit.IconTerminal,
	"write_stdin":             kit.IconTerminal,
	"stop_command":            kit.IconTerminal,
	"list_commands":           kit.IconTerminal,
	"read_file":               kit.IconFileText,
	"apply_patch":             kit.IconPencil,
	"edit_file":               kit.IconPencil,
	"write_file":              kit.IconPencil,
	"copy_file":               kit.IconCopy,
	"glob":                    kit.IconSearch,
	"grep":                    kit.IconSearch,
	"spawn_agent":             kit.IconBot,
	"send_message":            kit.IconArrowUpRight,
	"wait_agent":              kit.IconCirclePause,
	"interrupt_agent":         kit.IconBan,
	"list_agents":             kit.IconBot,
	"read_session_history":    kit.IconRotateCcw,
	"list_executors":          kit.IconTerminal,
	"send_world_message":      kit.IconArrowUpRight,
	"list_world_peers":        kit.IconRelay,
	"get_world_message":       kit.IconMail,
	"inspect_world_peer":      kit.IconSearch,
	"read_world_conversation": kit.IconRotateCcw,
	"interrupt_world_session": kit.IconBan,
	"terminal_list":           kit.IconTerminal,
	"terminal_open":           kit.IconTerminal,
	"terminal_close":          kit.IconTerminal,
	"terminal_send_keys":      kit.IconTerminal,
	"terminal_capture":        kit.IconTerminal,
	"list_skills":             kit.IconFileText,
	"search_skills":           kit.IconSearch,
	"get_skill":               kit.IconFileText,
	"list_agent_definitions":  kit.IconBot,
	"get_agent_options":       kit.IconBot,
	"set_agent_option":        kit.IconBot,
	"reload_agent":            kit.IconBot,
}

// normalizeToolName 将已登记的工具别名转成内置工具名。
func normalizeToolName(name string) string {
	// 1. 剥离显示前缀，只接受登记的名称。
	alias := strings.TrimPrefix(name, "Run ")
	for _, prefix := range []string{"mcp__openvaala__", "mcp_openvaala_", "openvaala/", "openvaala:", "MCP Tool "} {
		if toolName, ok := strings.CutPrefix(alias, prefix); ok {
			toolName = strings.TrimSpace(toolName)
			if _, registered := toolIcons[toolName]; registered {
				return toolName
			}
		}
	}
	return name
}

// getToolIcon 按已归一的工具名选择工具卡图标。
func getToolIcon(name string) *ui.SVG {
	// 1. 内置工具取登记图标，其他工具使用通用图标。
	return cmp.Or(toolIcons[name], kit.IconWrench)
}

// getToolAction 从原始调用生成动作标题和单行参数预览。
func (d *Desktop) getToolAction(tab *sessionTab, call *defs.ToolCall, generating bool) (string, []kit.ActivityPart) {
	// 1. 读取内置动作文案，未登记工具显示原名。
	name, arguments := normalizeToolName(call.Name), call.Arguments
	if name == "" {
		return d.t("process.preparingTool"), nil
	}
	title := d.t("process.actions." + name)
	if title == "process.actions."+name {
		title = name
		if m := strings.SplitN(name, "__", 3); len(m) == 3 && m[0] == "mcp" && m[1] != "" && m[2] != "" {
			title = m[1] + "/" + m[2]
		}
	}
	if generating && name == "spawn_agent" {
		return d.t("process.delegating"), nil
	}
	if generating && name == "send_message" {
		return fmt.Sprintf(d.t("process.preparing"), title), nil
	}
	// 2. 先取专用主参数，再取显式摘要，最后从未登记工具取首个字符串参数。
	var args map[string]any
	complete := json.Unmarshal([]byte(arguments), &args) == nil
	field := func(key string) string {
		v, _, _ := strings.Cut(stringField(args, key), "\n")
		return strings.TrimSpace(v)
	}

	var parts []kit.ActivityPart
	add := func(code bool, values ...string) {
		for _, v := range values {
			if v != "" {
				parts = append(parts, kit.ActivityPart{Text: v, Code: code})
			}
		}
	}
	switch name {
	case "read_file", "edit_file", "write_file":
		add(true, shortToolPath(field("path")))
		if name == "write_file" && len(parts) == 0 {
			title = d.t("process.actions.writeFileWithoutPath")
		}
	case "copy_file":
		defaultID, _ := getWorkLocation(tab.workspace.record)
		add(true, getCopyFileRoute(args, field("executor"), defaultID))
	case "bash":
		add(true, field("command"))
	case executor.CodeExecToolName:
		names, searchUsed := tools.GetCodeModeToolNames(arguments)
		if len(names) == 0 && searchUsed {
			add(true, d.t("process.actions.findTools"))
		} else {
			add(true, strings.Join(names, d.t("process.actions.codeToolSeparator")))
		}
	case "web_fetch", "fetch_url":
		add(true, field("url"))
	case "glob", "grep":
		add(true, field("pattern"), shortToolPath(field("path")))
	case "apply_patch":
		var paths []string
		for _, line := range strings.Split(stringField(args, "patch"), "\n") {
			for _, prefix := range []string{"*** Add File: ", "*** Delete File: ", "*** Update File: "} {
				if path, ok := strings.CutPrefix(line, prefix); ok {
					paths = append(paths, shortToolPath(strings.TrimSpace(path)))
				}
			}
		}
		add(true, strings.Join(paths, ", "))
	case "read_command_output", "stop_command":
		add(true, field("command_id"))
	case "write_stdin", "terminal_send_keys":
		id, key := field("command_id"), "chars"
		if name == "terminal_send_keys" {
			id, key = field("terminal_id"), "keys"
		}
		add(true, id)
		if chars, ok := args[key].(string); ok {
			if name == "write_stdin" && id != "" {
				add(false, "←")
			}
			q, _ := json.Marshal(chars)
			add(true, string(q))
		}
	case "spawn_agent":
		if agent := cmp.Or(field("agent_name"), tab.getSessionInfo().Session.AgentName); agent != "" {
			title = d.t("process.delegateTo")
			add(true, agent)
		}
		add(true, field("model"), field("reasoning_effort"))
		add(false, cmp.Or(field("task_name"), field("message")))
	case "send_message":
		if id := field("session_id"); id != "" {
			tab.workspace.sessionInfosChanged.Get()
			recipient := getSingleLine(d.getSessionName(tab.workspace, defs.SessionID(id)))
			title = d.t("process.sendTo")
			add(recipient == id, recipient)
		}
		add(false, field("message"))
	case "send_world_message":
		add(true, field("to"))
		add(false, field("message"))
	case "inspect_world_peer":
		add(true, field("to"))
	case "get_world_message":
		add(true, cmp.Or(field("message_id"), field("thread_id")))
	case "read_world_conversation":
		add(true, cmp.Or(field("conversation_id"), field("thread_id")))
	case "interrupt_world_session":
		add(true, cmp.Or(field("session_id"), field("conversation_id"), field("thread_id")))
	case "interrupt_agent", "read_session_history", "reload_agent":
		add(true, field("session_id"))
	case "list_executors":
		if args["refresh_tools"] == true {
			add(false, d.t("process.refreshTools"))
		}
	case "get_agent_options":
		add(true, cmp.Or(field("agent_name"), field("session_id")))
	case "set_agent_option":
		add(true, field("session_id"))
		opt := cmp.Or(field("id"), field("kind"))
		add(true, opt)
		if v := field("value"); v != "" {
			if opt != "" {
				add(false, "=")
			}
			add(true, v)
		}
	case "terminal_close", "terminal_capture":
		add(true, field("terminal_id"))
		if n, ok := args["lines"].(float64); name == "terminal_capture" && ok && n != 0 {
			key := "process.lines_other"
			if n == 1 {
				key = "process.lines_one"
			}
			add(false, fmt.Sprintf(d.t(key), int(n)))
		}
	case "terminal_open":
		add(true, shortToolPath(field("directory"))+tab.workspace.executorSuffix(field("executor_id")))
	case "search_skills":
		add(false, field("query"))
	case "get_skill":
		add(true, field("name"), shortToolPath(field("file")))
	}
	if len(parts) == 0 {
		summary := field("toolSummary")
		add((strings.HasPrefix(summary, "https://") || strings.HasPrefix(summary, "http://")) && !strings.ContainsAny(summary, " \t"), summary)
		if _, registered := toolIcons[name]; complete && !registered && summary == "" {
			text, _, _ := strings.Cut(getFirstStringArgument(arguments), "\n")
			add(false, strings.TrimSpace(text))
		}
	}
	if generating {
		title = fmt.Sprintf(d.t("process.preparing"), title)
	}
	return title, parts
}

// getCopyFileRoute 生成复制的来源和目标路径摘要。
func getCopyFileRoute(args map[string]any, targetID, defaultID string) string {
	// 1. Windows 和 Unix 路径都只取最后一段。
	base := func(value string) string {
		value = strings.TrimRight(value, `/\`)
		return value[strings.LastIndexAny(value, `/\`)+1:]
	}
	source, target := base(stringField(args, "source_path")), base(stringField(args, "target_path"))
	if source == "" || target == "" {
		return ""
	}
	sourceID := cmp.Or(stringField(args, "source_executor"), defaultID)
	targetID = cmp.Or(targetID, defaultID)
	if targetID != sourceID {
		if source == target {
			target = targetID
		} else {
			target = targetID + ":" + target
		}
	}
	return sourceID + ":" + source + " → " + target
}

// warningView 绘制一行带警告图标的提示，用于输出被截断、补丁部分应用这类不影响阅读的告警。
func (d *Desktop) warningView(message string) {
	// 1. 图标与文字同色，垂直居中。
	t := kit.GetTheme()
	ui.Row().Style(style.Gap(t.Space(2)), style.Align(style.Center)).Children(func() {
		ui.Icon(kit.IconTriangleAlert).Style(style.Width(kit.IconSizeSmall), style.Height(kit.IconSizeSmall), style.NoShrink(true), style.TextColor(t.Colors.Warning))
		kit.FieldMessage(kit.MessageWarning, message)
	})
}

func shortToolPath(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) > 0 && (parts[0] == "." || parts[0] == "~" || strings.HasSuffix(parts[0], ":")) {
		parts = parts[1:]
	}
	if len(parts) > 3 {
		return ".../" + strings.Join(parts[len(parts)-3:], "/")
	}
	return s
}

// getToolFilePaths 只识别文件读写参数与结构化补丁，已删除、读取失败或非文本文件只显示名字。
func getToolFilePaths(name, arguments string, result *defs.ToolResult) ([]toolFilePath, string) {
	switch name {
	case "read_file", "edit_file", "write_file", "apply_patch":
	default:
		return nil, ""
	}
	var args struct{ Path, Patch, Executor string }
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return nil, ""
	}
	if name == "apply_patch" {
		changes, err := tools.GetPatchFileChanges(args.Patch)
		if err != nil {
			return nil, ""
		}
		var applied struct{ Added, Updated []string }
		if result != nil && result.Error != nil {
			_ = json.Unmarshal(unpackToolResultContent(name, result.Content), &applied)
		}
		var paths []toolFilePath
		for _, f := range changes {
			appliedFile := result != nil && !isToolResultInterrupted(result) && (result.Error == nil || slices.Contains(applied.Added, f.Path) || slices.Contains(applied.Updated, f.Path))
			paths = append(paths, toolFilePath{f.Path, f.Kind != tools.PatchFileDelete && appliedFile})
		}
		return paths, args.Executor
	}
	if args.Path == "" {
		return nil, ""
	}
	openable := result != nil && result.Error == nil && !result.IsOutcomeUnknown() && len(result.Images) == 0
	if openable && name == "read_file" {
		var meta struct {
			Size     int64
			MimeType string `json:"mime_type"`
		}
		_ = json.Unmarshal(unpackToolResultContent(name, result.Content), &meta)
		openable = meta.Size <= 4<<20 && meta.MimeType == ""
	}
	return []toolFilePath{{args.Path, openable}}, args.Executor
}

// getToolFileLocation 将发起调用的会话和执行器目录转换为 file/read 接受的位置。
func (tab *sessionTab) getToolFileLocation(turnID defs.TurnID, toolName, requested string, result *defs.ToolResult, name string) defs.FileLocation {
	if result == nil {
		return defs.FileLocation{}
	}
	id := result.Executor
	session := tab.getSessionInfo().Session
	if ext := session.External; ext != nil {
		if id != "" && id != ext.ExecutorID || requested != "" && requested != ext.ExecutorID || id == "" && requested == "" && !isACPFileReceipt(toolName, result.Content) {
			return defs.FileLocation{}
		}
		id = ext.ExecutorID
	}
	loc, _ := tab.getWorkspaceFileLocation(session, tab.turns[turnID], id, name)
	return loc
}

// getWorkspaceFileLocation 核对来源 Session、Executor 和当轮根目录，返回 file/read 接受的相对路径。
func (tab *sessionTab) getWorkspaceFileLocation(session defs.Session, turn defs.Turn, id, name string) (defs.FileLocation, string) {
	var none defs.FileLocation
	if tab.workspace.record.ID == "" || tab.sessionID == "" || id == "" || strings.ContainsRune(name, 0) {
		return none, ""
	}
	if session.ID == "" {
		return none, ""
	}
	settings := tab.workspace.record.ExecutorSettings
	var cwd string
	if ext := session.External; ext != nil {
		if id != ext.ExecutorID || !isTargetAbsPath(name) {
			return none, ""
		}
		cwd = ext.Cwd
	} else {
		// 原生工具必须拿到这次调用的执行结果、当轮工作根和当前工作根。
		if turn.SessionID != session.ID || turn.ConversationID != tab.workspace.record.ID {
			return none, ""
		}
		for _, e := range turn.Executors {
			if e.ID == id {
				cwd = e.WorkspaceDirectory
				break
			}
		}
		readDir := settings.WorkspaceDirectories[id]
		if readDir == "" && tab.workspace.server != nil {
			for _, e := range tab.workspace.server.executors {
				if e.ID == id {
					readDir = e.WorkspaceDirectory
					break
				}
			}
		}
		if hasTargetDrive(cwd) || strings.HasPrefix(cwd, `\\`) {
			readDir = strings.ReplaceAll(readDir, `\`, "/")
			if !strings.EqualFold(strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/"), strings.TrimRight(readDir, "/")) {
				return none, ""
			}
		} else if cwd != readDir {
			return none, ""
		}
	}
	// 2. 将 Windows 文件名转为读取接口使用的斜杠路径，再按目录边界去掉工作根。
	if !settings.IsExecutorAvailable(id) || !isTargetAbsPath(cwd) || strings.HasPrefix(cwd, "//") {
		return none, ""
	}
	windows := hasTargetDrive(cwd) || strings.HasPrefix(cwd, `\\`)
	if windows {
		name = strings.ReplaceAll(name, `\`, "/")
	} else if strings.Contains(name, `\`) || strings.HasPrefix(name, "//") || hasTargetDrive(name) {
		return none, ""
	}
	if strings.HasSuffix(name, "/") || path.Base(name) == "." || path.Base(name) == ".." || hasTargetDrive(name) && !isTargetAbsPath(name) {
		return none, ""
	}
	clean := path.Clean(name)
	if isTargetAbsPath(name) {
		root := strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/") + "/"
		if strings.HasPrefix(name, "//") && windows {
			clean = "/" + clean
		}
		if len(clean) < len(root) || windows && !strings.EqualFold(clean[:len(root)], root) || !windows && !strings.HasPrefix(clean, root) {
			return none, ""
		}
		clean = clean[len(root):]
	}
	if !validFilePath(clean) {
		return none, ""
	}
	return defs.FileLocation{ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, ExecutorID: id, Path: clean}, cwd
}

// isACPFileReceipt 没有 Executor 的回执是否可辨认为 ACP 驱动自己的文件工具？
func isACPFileReceipt(tool string, body json.RawMessage) bool {
	switch tool {
	case "read_file":
		var fields map[string]any
		if json.Unmarshal(body, &fields) != nil || len(fields) != 2 {
			return false
		}
		_, p := fields["path"].(string)
		_, c := fields["content"].(string)
		return p && c
	case "edit_file", "write_file":
		var text string
		if json.Unmarshal(body, &text) != nil || string(body) == "null" {
			return false
		}
		text = strings.TrimSpace(text)
		return !strings.HasPrefix(text, "{") && !strings.HasPrefix(text, "[")
	}
	return false
}
