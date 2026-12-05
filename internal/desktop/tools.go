package desktop

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor/tools"
	"github.com/egoist/mygo/ui"
)

// toolView 把工具调用画成一行 ActivityCard，展开后按内置工具类别显示参数、输出与来源链接。
func (d *Desktop) toolView(tab *sessionTab, c *ui.Context, call *defs.ToolCall, result *defs.ToolResult, view viewItem) {
	// 1. 折叠态按源数据缓存摘要和失败判定，不反序列化完整参数与结果表。
	key := "tool-" + call.CallID
	t := kit.GetTheme(c)
	root := ui.Column(c.Key(key)).MinWidth(0)
	summaryCache := ui.Local(root, toolSummaryCacheKey{}, func() toolSummaryCache { return toolSummaryCache{} })
	resultContent := ""
	resultHasError := false
	hasResult := result != nil
	if result != nil {
		resultContent = string(result.Content)
		resultHasError = result.Error != nil
	}
	if strings.HasSuffix(call.Name, "terminal_open") || summaryCache.Title == "" || summaryCache.Language != d.preferences.Language || summaryCache.Status != call.Status || summaryCache.Streaming != view.Streaming || summaryCache.Name != call.Name || summaryCache.Arguments != call.Arguments || summaryCache.ResultContent != resultContent || summaryCache.ResultHasError != resultHasError || summaryCache.HasResult != hasResult {
		summaryCache.Language, summaryCache.Status, summaryCache.Streaming = d.preferences.Language, call.Status, view.Streaming
		summaryCache.Name = call.Name
		summaryCache.Arguments = call.Arguments
		summaryCache.ResultContent = resultContent
		summaryCache.ResultHasError = resultHasError
		summaryCache.HasResult = hasResult
		summaryCache.Title, summaryCache.Parts = d.getToolAction(tab, call, view.Streaming && call.Status == "")
		summaryCache.Failed = isToolFailed(call.Name, result)
		summaryCache.FilePaths, summaryCache.RequestedExecutor = getToolFilePaths(call, result)
	}
	status := getToolActivityStatus(call, result, summaryCache.Failed, d.isProcessTurnRunning(tab, view.Item.TurnID))
	opt := kit.ActivityCardOpt{Icon: getToolIcon(call.Name), Title: summaryCache.Title, Parts: summaryCache.Parts, Status: status, Shimmer: status == kit.ActivityRunning}
	// 路径与展开按钮并列；会话或执行位置的事实晚到时，用本帧已有记录重新定位，不探测磁盘。
	var paths []defs.FileLocation
	for _, file := range summaryCache.FilePaths {
		loc := defs.FileLocation{}
		if file.openable {
			loc = tab.getToolFileLocation(view.Item.TurnID, call.Name, summaryCache.RequestedExecutor, result, file.path)
		}
		paths = append(paths, loc)
	}
	drawPath := func(i int, short bool) {
		f, loc := summaryCache.FilePaths[i], paths[i]
		label := f.path
		if short {
			label = shortToolPath(label)
		}
		if loc.Path == "" {
			t.TextRole(ui.Text(c, label).SingleLine().Shrink(1).MinWidth(0), kit.TextCode).TextColor(t.Colors.Muted)
			return
		}
		link := kit.LinkWithSuffix(c.Key(f.path), label, tab.workspace.executorSuffix(loc.ExecutorID), kit.TextCode).AlignSelf(ui.Start).Shrink(1).MinWidth(0).Cursor(ui.CursorPointer).Label(f.path)
		if link.Clicked() {
			pane, _ := tab.workspace.getSessionPane(tab.sessionID)
			d.openWorkspaceFile(tab.workspace, pane, loc, nil)
		}
	}
	if slices.ContainsFunc(paths, func(loc defs.FileLocation) bool { return loc.Path != "" }) {
		opt.Extra = func() {
			for i := range paths {
				if i > 0 {
					ui.Text(c, ", ").TextColor(t.Colors.Muted)
				}
				drawPath(i, true)
			}
		}
	}
	// 仅在有值时绘制事实行。
	showFacts := func(facts []kit.Fact) {
		if len(facts) > 0 {
			kit.Facts(c, facts...)
		}
	}
	root.Children(func() {
		d.activityItem(tab, c, key, view, opt, nil, func() {
			// 2. 只有展开后才解析完整参数与结果，并按原文缓存避免后续帧重复反序列化。
			detailCache := ui.Local(root, toolDetailCacheKey{}, func() toolDetailCache { return toolDetailCache{} })
			if detailCache.Arguments != call.Arguments {
				detailCache.Arguments = call.Arguments
				detailCache.Args = nil
				decoder := json.NewDecoder(strings.NewReader(call.Arguments))
				decoder.UseNumber()
				if decoder.Decode(&detailCache.Args) != nil {
					detailCache.Args = nil
				}
			}
			if detailCache.ResultContent != resultContent {
				detailCache.ResultContent = resultContent
				detailCache.Content = nil
				if result != nil {
					decoder := json.NewDecoder(strings.NewReader(resultContent))
					decoder.UseNumber()
					if decoder.Decode(&detailCache.Content) != nil {
						detailCache.Content = nil
					}
					detailCache.HistoryJSON, detailCache.SessionStatus = nil, nil
					switch call.Name {
					case "read_session_history":
						var raw struct {
							Items json.RawMessage `json:"items"`
						}
						_ = json.Unmarshal(result.Content, &raw)
						detailCache.HistoryJSON = raw.Items
					case "list_agents":
						var raw struct {
							Sessions []struct {
								Status json.RawMessage `json:"status"`
							} `json:"sessions"`
						}
						if json.Unmarshal(result.Content, &raw) == nil {
							for _, session := range raw.Sessions {
								detailCache.SessionStatus = append(detailCache.SessionStatus, session.Status)
							}
						}
					}
				}
			}
			args, content := detailCache.Args, detailCache.Content
			// 3. 专用展示保留全参数 JSON 作为独立调试入口。
			switch call.Name {
			case "bash", "read_command_output", "write_stdin", "stop_command":
				if call.Name == "bash" {
					d.outputView(c, d.t("run.command"), d.t("copy.command"), stringField(args, "command"))
				}
				if call.Name == "write_stdin" {
					d.outputView(c, d.t("input"), d.t("copy.output"), stringField(args, "chars"))
				}
				showFacts(append(getFacts(args, "cwd"), getFacts(content, "command_id", "status", "exit_code", "stop_reason", "written_bytes", "next_cursor")...))
				if failure := stringField(content, "error"); failure != "" {
					kit.FieldMessage(c, kit.MessageError, failure).Selectable()
				}
				output := stringField(content, "output")
				if result == nil {
					output = tab.toolProgress[call.CallID]
				}
				if output != "" {
					d.ansiOutputView(c, output)
				}
				if content["has_more"] == true || content["truncated"] == true {
					d.warningView(c, fmt.Sprintf(d.t("output.truncated.lines"), countOutputLines(output)))
				}
			case "list_commands":
				if commands, ok := content["commands"].([]any); ok {
					for _, entry := range commands {
						command, ok := entry.(map[string]any)
						if !ok {
							continue
						}
						ui.Column(c.Key(stringField(command, "command_id"))).Gap(t.Space(1)).Children(func() {
							ui.Row(c).Gap(t.Space(2)).AlignItems(ui.Baseline).Children(func() {
								t.TextRole(ui.Text(c, stringField(command, "command_id")), kit.TextCode).TextColor(t.Colors.Muted)
								t.TextRole(ui.Text(c, stringField(command, "status")), kit.TextUI).TextColor(t.Colors.Muted)
							})
							t.TextRole(ui.Text(c, stringField(command, "command")).MinWidth(0).Selectable(), kit.TextCode)
							showFacts(getFacts(command, "cwd", "exit_code", "stop_reason", "interactive"))
						})
					}
				}
			case "read_file":
				if len(paths) > 0 {
					drawPath(0, false)
				} else {
					t.TextRole(ui.Text(c, stringField(args, "path")).MinWidth(0).Selectable(), kit.TextCode)
				}
				if text, ok := content["content"].(string); ok {
					d.outputView(c, d.t("file.content"), d.t("copy.output"), text)
				}
				showFacts(getFacts(content, "offset", "next_offset", "size", "eof"))
				if content["truncated"] == true {
					text, _ := content["content"].(string)
					d.warningView(c, fmt.Sprintf(d.t("output.truncated.lines"), countOutputLines(text)))
				}
			case "apply_patch":
				for i := range paths {
					drawPath(i, false)
				}
				patch := stringField(args, "patch")
				d.diffView(c, patch)
				if content["outcome"] == "partially_applied" {
					d.warningView(c, d.t("partially.applied"))
					d.jsonView(c, "applied-files", d.t("applied.files.and.error"), result.Content, kit.JSONOpt{})
				}
			case "spawn_agent":
				d.markdownView(tab, c, view.Item.ID, stringField(args, "message"), false)
				showFacts(getFacts(args, "agent_name", "model", "reasoning_effort", "fork_turns"))
				sessionID := stringField(content, "session_id")
				for _, info := range tab.workspace.sessionInfos {
					if info.Session.ParentCallID == call.CallID {
						sessionID = string(info.Session.ID)
					}
				}
				d.sessionLink(c, tab, defs.SessionID(sessionID)).AlignSelf(ui.Start)
			case "send_message":
				d.sessionLink(c, tab, defs.SessionID(stringField(args, "session_id"))).AlignSelf(ui.Start)
				d.markdownView(tab, c, view.Item.ID, stringField(args, "message"), false)
				showFacts(getFacts(args, "mode", "model"))
			case "wait_agent":
				ui.Text(c, stringField(content, "reason"))
				if from, ok := content["from"].([]any); ok {
					for _, id := range from {
						if value, ok := id.(string); ok {
							d.sessionLink(c, tab, defs.SessionID(value)).AlignSelf(ui.Start)
						}
					}
				}
			case "interrupt_agent":
				d.sessionLink(c, tab, defs.SessionID(stringField(args, "session_id"))).AlignSelf(ui.Start)
				ui.Text(c, stringField(content, "status"))
			case "list_agents":
				if sessions, ok := content["sessions"].([]any); ok {
					for index, entry := range sessions {
						value, _ := entry.(map[string]any)
						sessionValue, _ := value["session"].(map[string]any)
						d.sessionLink(c, tab, defs.SessionID(stringField(sessionValue, "id"))).AlignSelf(ui.Start)
						if index < len(detailCache.SessionStatus) {
							d.jsonView(c, "session-"+stringField(sessionValue, "id"), stringField(sessionValue, "task_name"), detailCache.SessionStatus[index], kit.JSONOpt{})
						}
					}
				}
			case "read_session_history":
				d.sessionLink(c, tab, defs.SessionID(stringField(args, "session_id"))).AlignSelf(ui.Start)
				d.jsonView(c, "history", d.t("history"), detailCache.HistoryJSON, kit.JSONOpt{})
			default:
				if result != nil {
					d.jsonView(c, "result", d.t("result"), result.Content, kit.JSONOpt{})
				}
			}
			if result != nil {
				if result.Error != nil {
					kit.FieldMessage(c, kit.MessageError, result.Error.Message).Selectable()
				}
				if result.Truncated {
					d.warningView(c, d.t("tool.result.truncated"))
				}
				d.toolResultImagesView(tab, c, result.Images)
			}
			d.jsonView(c, "full-arguments", d.t("full.arguments"), json.RawMessage(call.Arguments), kit.JSONOpt{Streaming: view.Streaming && call.Status == ""})
		})
	})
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

// toolResultImagesView 在工具结果详情绘制图片。
func (d *Desktop) toolResultImagesView(tab *sessionTab, c *ui.Context, images []*defs.ImageContent) {
	// 1. 依照结果里的顺序显示图片。
	for index, image := range images {
		if image != nil {
			d.imageView(tab, c.Key(index), image, 200)
		}
	}
}

// getToolActivityStatus 由调用与结果事实得到标题行状态：生成参数和执行中为 running，无结果且 Turn 已结束为 interrupted，成功为空。
func getToolActivityStatus(call *defs.ToolCall, result *defs.ToolResult, failed, turnRunning bool) kit.ActivityStatus {
	// 1. 有结果时按缓存的失败判定返回。
	if result != nil {
		if failed {
			return kit.ActivityFailed
		}
		return ""
	}
	// 2. 无结果时区分被中断与仍在执行。
	if call.Status == defs.ToolCallInterrupted {
		return kit.ActivityInterrupted
	}
	if !turnRunning {
		return kit.ActivityInterrupted
	}
	return kit.ActivityRunning
}

// isProcessTurnRunning 这一步所在的 Turn 是否仍在运行？
func (d *Desktop) isProcessTurnRunning(tab *sessionTab, id defs.TurnID) bool {
	return tab.turns[id].Status == defs.TurnStatusRunning || id != "" && tab.getSessionInfo().ActiveTurnID == id
}

// applyToolProgress 将实时输出关联到真正 CallID，不创建伪工具结果。
func (tab *sessionTab) applyToolProgress(event *runtimeclient.ToolProgress) {
	// 1. 实时输出只属于对应工具的阅读附加数据。
	if tab.toolProgress == nil {
		tab.toolProgress = map[string]string{}
	}
	var output string
	if json.Unmarshal(event.Progress.Content, &output) == nil {
		tab.toolProgress[event.Progress.CallID] += output
		return
	}
	tab.toolProgress[event.Progress.CallID] += string(event.Progress.Content)
}

func stringField(value map[string]any, key string) string {
	result, _ := value[key].(string)
	return result
}

// isToolFailed 工具错误或命令非零退出是否构成失败？
func isToolFailed(name string, result *defs.ToolResult) bool {
	// 1. 命令主动 stopped 与失败退出区分，其他工具使用实际 ToolError。
	if result == nil {
		return false
	}
	if result.Error != nil {
		return true
	}
	if name != "bash" && name != "read_command_output" && name != "stop_command" {
		return false
	}
	var command struct {
		Status     string `json:"status"`
		ExitCode   *int   `json:"exit_code"`
		StopReason string `json:"stop_reason"`
	}
	if json.Unmarshal(result.Content, &command) != nil {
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

// diffView 将工具补丁转换为真实片段行，按原文缓存避免每帧重复切分，不把 @@ 上下文猜成完整文件行号。
func (d *Desktop) diffView(c *ui.Context, patch string) {
	// 1. 原文变化时重新解析行种类和摘要，复制保留原始补丁文本。
	t := kit.GetTheme(c)
	root := ui.Column(c)
	cache := ui.Local(root, diffCacheKey{}, func() diffCache { return diffCache{} })
	if cache.Lines == nil || cache.Patch != patch {
		cache.Patch = patch
		cache.Summary = patchSummary(patch)
		rawLines := strings.Split(patch, "\n")
		lines := make([]kit.PatchLine, 0, len(rawLines))
		for _, text := range rawLines {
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
		cache.Lines = lines
	}
	state := ui.Local(root, patchScrollKey{}, func() ui.ListState { return ui.ListState{} })
	root.Children(func() {
		kit.PatchLines(c, state, cache.Lines, kit.PatchOpt{Title: cache.Summary, CopyLabel: d.t("copy.patch"), Source: patch}).Height(getOutputHeight(patch, 360, &t)).MinHeight(80)
	})
}

// ansiOutputView 使用通用 ANSI 阅读器，流式命令只在阅读位置贴底时跟随。
func (d *Desktop) ansiOutputView(c *ui.Context, text string) {
	// 1. 同一工具输出保留原生滚动状态，不执行控制序列。
	t := kit.GetTheme(c)
	root := ui.Column(c)
	state := ui.Local(root, commandOutputScrollKey{}, func() ui.ListState { return ui.ListState{FollowEnd: true} })
	root.Children(func() {
		kit.ANSIOutput(c, text, state, kit.ANSIOutputOpt{Title: d.t("output"), CopyLabel: d.t("copy.output")}).Height(getOutputHeight(text, 320, &t)).MinHeight(60)
	})
}

// getToolIcon 返回工具调用卡片使用的图标。
func getToolIcon(name string) *ui.SVG {
	switch name {
	case "bash", "read_command_output", "write_stdin", "stop_command", "list_commands":
		return kit.IconTerminal
	case "read_file":
		return kit.IconFileText
	case "glob", "grep":
		return kit.IconSearch
	case "apply_patch", "edit_file", "write_file":
		return kit.IconPencil
	case "spawn_agent", "send_message", "wait_agent", "interrupt_agent", "list_agents", "list_executors", "read_session_history":
		return kit.IconBot
	default:
		return kit.IconWrench
	}
}

// getToolAction 按工具身份显示动作和一行主参数，委派和发送消息使用真实接收方。
func (d *Desktop) getToolAction(tab *sessionTab, call *defs.ToolCall, generating bool) (string, []kit.ActivityPart) {
	// 1. 仅识别已登记的 OpenVaala MCP 别名，其他 MCP 工具保留服务器名。
	name := call.Name
	if name == "" {
		return d.t("process.preparingTool"), nil
	}
	for _, prefix := range []string{"mcp__openvaala__", "mcp_openvaala_", "openvaala/"} {
		if tool, ok := strings.CutPrefix(strings.TrimPrefix(name, "Run "), prefix); ok && d.translations["en"]["process.actions."+tool] != "" {
			name = tool
			break
		}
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
	// 2. 只预览完整参数，路径最多显示末三级，未知工具只接受其显式摘要。
	var args map[string]any
	_ = json.Unmarshal([]byte(call.Arguments), &args)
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
	case "bash":
		add(true, field("command"))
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
			recipient := getSingleLine(d.getSessionName(defs.SessionID(id)))
			title = d.t("process.sendTo")
			add(recipient == id, recipient)
		}
		add(false, field("message"))
	case "send_world_message", "inspect_world_peer":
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
	}
	if generating {
		title = fmt.Sprintf(d.t("process.preparing"), title)
	}
	return title, parts
}

// getToolPreview 返回工具调用的单行参数摘要；没有专用摘要的工具（MCP 工具、未知工具）取第一个字符串参数。
func getToolPreview(name string, arguments string) string {
	var args map[string]any
	_ = json.Unmarshal([]byte(arguments), &args)
	var preview string
	switch name {
	case "bash":
		preview = stringField(args, "command")
	case "read_file", "edit_file", "write_file":
		preview = stringField(args, "path")
	case "apply_patch":
		preview = patchSummary(stringField(args, "patch"))
	case "spawn_agent":
		preview = stringField(args, "task_name")
	case "send_message":
		preview = stringField(args, "message")
	default:
		preview = getFirstStringArgument(arguments)
	}
	return strings.ReplaceAll(preview, "\n", " ")
}

// warningView 绘制一行带警告图标的提示，用于输出被截断、补丁部分应用这类不影响阅读的告警。
func (d *Desktop) warningView(c *ui.Context, message string) {
	// 1. 图标与文字同色，垂直居中。
	t := kit.GetTheme(c)
	ui.Row(c).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, kit.IconTriangleAlert).Size(kit.IconSizeDefault, kit.IconSizeDefault).Shrink(0).TextColor(t.Colors.Warning)
		kit.FieldMessage(c, kit.MessageWarning, message)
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
func getToolFilePaths(call *defs.ToolCall, result *defs.ToolResult) ([]toolFilePath, string) {
	switch call.Name {
	case "read_file", "edit_file", "write_file", "apply_patch":
	default:
		return nil, ""
	}
	var args struct{ Path, Patch, Executor string }
	if json.Unmarshal([]byte(call.Arguments), &args) != nil {
		return nil, ""
	}
	if call.Name == "apply_patch" {
		changes, err := tools.GetPatchFileChanges(args.Patch)
		if err != nil {
			return nil, ""
		}
		var applied struct{ Added, Updated []string }
		if result != nil && result.Error != nil {
			_ = json.Unmarshal(result.Content, &applied)
		}
		var paths []toolFilePath
		for _, f := range changes {
			appliedFile := result != nil && (result.Error == nil || slices.Contains(applied.Added, f.Path) || slices.Contains(applied.Updated, f.Path))
			paths = append(paths, toolFilePath{f.Path, f.Kind != tools.PatchFileDelete && appliedFile})
		}
		return paths, args.Executor
	}
	if args.Path == "" {
		return nil, ""
	}
	openable := result != nil && result.Error == nil && len(result.Images) == 0
	if openable && call.Name == "read_file" {
		var meta struct {
			Size     int64
			MimeType string `json:"mime_type"`
		}
		_ = json.Unmarshal(result.Content, &meta)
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
	if tab.workspace.record.ID == "" || tab.sessionID == "" || id == "" || strings.ContainsRune(name, 0) || strings.HasSuffix(name, "/") || strings.HasPrefix(name, "//") || strings.Contains(name, "\\") || len(name) > 1 && name[1] == ':' {
		return none, ""
	}
	if session.ID == "" {
		return none, ""
	}
	settings := tab.workspace.record.ExecutorSettings
	var cwd string
	if ext := session.External; ext != nil {
		if id != ext.ExecutorID || !path.IsAbs(name) {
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
		if cwd != readDir {
			return none, ""
		}
	}
	if !settings.IsExecutorAvailable(id) || !path.IsAbs(cwd) || strings.HasPrefix(cwd, "//") || path.Base(name) == "." || path.Base(name) == ".." {
		return none, ""
	}
	clean := path.Clean(name)
	if path.IsAbs(clean) {
		var ok bool
		clean, ok = strings.CutPrefix(clean, strings.TrimSuffix(cwd, "/")+"/")
		if !ok {
			return none, ""
		}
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
