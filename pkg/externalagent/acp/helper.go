package acp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/prompt"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	sdk "github.com/coder/acp-go-sdk"
)

// mergeParamOverwrite 将同一方法的配置依次合并，并按 SDK 请求类型解码。
func mergeParamOverwrite[T any](req T, method string, overwrites ...map[string]map[string]any) (T, error) {
	var fields map[string]any
	for _, byMethod := range overwrites {
		patch := byMethod[method]
		if len(patch) == 0 {
			continue
		}
		if fields == nil {
			raw, err := json.Marshal(req)
			if err != nil {
				return req, err
			}
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&fields); err != nil {
				return req, err
			}
		}
		mergeParamFields(fields, patch)
	}
	if fields == nil {
		return req, nil
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return req, err
	}
	var merged T
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	err = decoder.Decode(&merged)
	return merged, err
}

func mergeParamFields(fields, patch map[string]any) {
	for key, value := range patch {
		if object, ok := value.(map[string]any); ok {
			nested, _ := fields[key].(map[string]any)
			if nested == nil {
				nested = make(map[string]any)
			}
			mergeParamFields(nested, object)
			fields[key] = nested
		} else {
			fields[key] = value
		}
	}
}

func (s *acpAgentSession) getParamOverwrites() []map[string]map[string]any {
	if s.openReq.Ephemeral {
		return []map[string]map[string]any{s.command.ParamOverwrite, s.command.EphemeralParamOverwrite}
	}
	return []map[string]map[string]any{s.command.ParamOverwrite}
}

type processLog struct{ ctx context.Context }

func (w processLog) Write(p []byte) (int, error) {
	if msg := strings.TrimSpace(string(p)); msg != "" {
		telemetry.GetLogger(w.ctx).Info("ACP stderr", "message", msg)
	}
	return len(p), nil
}

// getPromptRequestID 从 SDK 写出的 Prompt 请求头读取 JSON-RPC ID。
func getPromptRequestID(frame []byte) string {
	// 1. SDK 先写信封，再写 params；从不含正文的信封读取 ID。
	head, _, _ := bytes.Cut(frame, []byte(`,"params":`))
	if !bytes.Contains(head, []byte(`"method":"session/prompt"`)) {
		return ""
	}
	var envelope struct{ ID json.RawMessage }
	_ = json.Unmarshal(slices.Concat(head, []byte("}")), &envelope)
	return string(envelope.ID)
}

func ptrValue[T any](p *T) (v T) {
	if p != nil {
		return *p
	}
	return v
}

// takeACPToolResultImages 将 ACP 图片块从工具正文移到工具结果的图片列表。
func takeACPToolResultImages(call *protocolToolCall) []*defs.ImageContent {
	// 1. 读取标准 ACP 图片块，保留其余内容。
	var images []*defs.ImageContent
	call.content = slices.DeleteFunc(call.content, func(block sdk.ToolCallContent) bool {
		if block.Content == nil || block.Content.Content.Image == nil {
			return false
		}
		image := block.Content.Content.Image
		mimeType, _, err := mime.ParseMediaType(image.MimeType)
		if err != nil || !strings.HasPrefix(mimeType, "image/") || image.Data == "" {
			return false
		}
		if _, err := base64.StdEncoding.DecodeString(image.Data); err != nil {
			return false
		}
		images = append(images, &defs.ImageContent{DataURL: "data:" + mimeType + ";base64," + image.Data})
		return true
	})
	if len(images) == 0 {
		return nil
	}

	// 2. 从 Claude 的原始结果数组中移除重复的图片块。
	if blocks, ok := call.rawOutput.([]any); ok {
		blocks = slices.DeleteFunc(blocks, func(block any) bool {
			fields, _ := block.(map[string]any)
			return fields["type"] == "image"
		})
		call.rawOutput = nil
		if len(blocks) > 0 {
			call.rawOutput = blocks
		}
	}
	if len(call.content) == 0 {
		call.content = nil
	}
	return images
}

// normalizeACPToolCall 将可对应的 ACP 工具转成 OpenVaala 工具卡片的名称、参数和结果。
func normalizeACPToolCall(call *protocolToolCall, status sdk.ToolCallStatus, images []*defs.ImageContent) (string, any, any) {
	// 1. 优先读取 ACP 原始结果；保留没有专用卡片的工具标题。
	fallbackTitle := call.title
	if fallbackTitle == "" {
		fallbackTitle = call.name
	}
	output := call.rawOutput
	if output == nil {
		output = call.content
	}

	// 2. 核对前缀后的内置工具名，保留原有参数和结果。
	for _, name := range []string{call.name, call.title} {
		name = strings.TrimPrefix(name, "Run ")
		for _, prefix := range []string{"mcp__openvaala__", "mcp_openvaala_", "openvaala/", "openvaala:", "MCP Tool "} {
			toolName, ok := strings.CutPrefix(name, prefix)
			if !ok {
				continue
			}
			toolName = strings.TrimSpace(toolName)
			switch toolName {
			case "bash", "read_command_output", "write_stdin", "stop_command", "list_commands",
				"apply_patch", "read_file", "edit_file", "write_file", "glob", "grep",
				"spawn_agent", "send_message", "wait_agent", "interrupt_agent", "list_agents", "read_session_history", "list_executors",
				"list_agent_definitions", "get_agent_options", "set_agent_option", "reload_agent",
				"send_world_message", "list_world_peers", "get_world_message", "inspect_world_peer", "read_world_conversation", "interrupt_world_session",
				"terminal_list", "terminal_open", "terminal_close", "terminal_send_keys", "terminal_capture",
				"list_skills", "search_skills", "get_skill":
				return toolName, call.input, output
			}
		}
	}

	// 3. 按 Claude 元数据识别编辑和写入；路径未到时也保留工具身份。
	arguments, _ := call.input.(map[string]any)
	filePath, _ := arguments["file_path"].(string)
	switch call.name {
	case "Edit", "MultiEdit", "Write":
		toolName := "edit_file"
		if call.name == "Write" {
			toolName = "write_file"
		}
		if filePath != "" {
			arguments = maps.Clone(arguments)
			delete(arguments, "file_path")
			arguments["path"] = filePath
			return toolName, arguments, output
		}
		return toolName, call.input, output
	}

	// 4. 转换文件读取、命令和 glob 的参数与结果。
	command, _ := arguments["command"].(string)
	pattern, _ := arguments["pattern"].(string)
	name := call.name
	if name == "" {
		switch {
		case call.title == "Read" || call.kind == sdk.ToolKindRead && strings.HasPrefix(call.title, "Read "):
			name = "Read"
		case call.title == "Bash" || call.kind == sdk.ToolKindExecute && call.title == command:
			name = "Bash"
		case call.title == "Glob":
			name = "Glob"
		}
	}
	isFinished := status == sdk.ToolCallStatusCompleted || status == sdk.ToolCallStatusFailed
	switch {
	case name == "Read" && filePath != "":
		if status == sdk.ToolCallStatusCompleted && len(images) > 0 && call.rawOutput == nil && len(call.content) == 0 {
			mimeType, _, _ := images[0].GetDataURLParts()
			output = map[string]any{"path": filePath, "mime_type": mimeType}
		} else if isFinished {
			text, ok := acpToolResultText(call)
			if !ok || status == sdk.ToolCallStatusFailed {
				break
			}
			lines := strings.Split(text, "\n")
			for i, line := range lines {
				if number, code, ok := strings.Cut(line, "\t"); ok {
					if _, err := strconv.Atoi(strings.TrimSpace(number)); err == nil {
						lines[i] = strings.TrimSpace(number) + ": " + code
					}
				}
			}
			output = map[string]any{"path": filePath, "content": strings.Join(lines, "\n")}
		}
		arguments = maps.Clone(arguments)
		delete(arguments, "file_path")
		arguments["path"] = filePath
		return "read_file", arguments, output
	case name == "Bash" && command != "":
		if isFinished {
			text, ok := acpToolResultText(call)
			if !ok {
				break
			}
			commandStatus := "exited"
			if background, _ := arguments["run_in_background"].(bool); background {
				commandStatus = "running"
			}
			if status == sdk.ToolCallStatusFailed {
				commandStatus = "failed"
			}
			output = map[string]any{"status": commandStatus, "output": text}
		}
		return "bash", arguments, output
	case name == "Glob" && pattern != "":
		return "glob", arguments, output
	}
	return fallbackTitle, call.input, output
}

// acpToolResultText 读取 Claude Code 的纯文本工具结果。
func acpToolResultText(call *protocolToolCall) (string, bool) {
	// 1. 优先使用原始文本，没有时读取 ACP 文本块。
	if call.rawOutput != nil {
		text, ok := call.rawOutput.(string)
		return text, ok
	}
	var texts []string
	for _, block := range call.content {
		if block.Content == nil || block.Content.Content.Text == nil {
			return "", false
		}
		text := block.Content.Content.Text.Text
		if rest, fenced := strings.CutPrefix(text, "```console\n"); fenced {
			text = strings.TrimSuffix(rest, "\n```")
		} else if rest, fenced := strings.CutPrefix(text, "```\n"); fenced {
			text = strings.TrimSuffix(rest, "\n```")
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n"), true
}

func rpcError(err error) error {
	var re *sdk.RequestError
	if errors.As(err, &re) {
		return fmt.Errorf("%s (code %d)", re.Message, re.Code)
	}
	return err
}

// cloneOptions 隔离调用方对组和选项切片的修改。
func cloneOptions(o defs.ExternalOptions) defs.ExternalOptions {
	copyGroup := func(g *defs.ExternalOptionGroup) *defs.ExternalOptionGroup {
		if g == nil {
			return nil
		}
		group := *g
		group.Options = slices.Clone(group.Options)
		return &group
	}
	o.Mode, o.Model, o.Thought = copyGroup(o.Mode), copyGroup(o.Model), copyGroup(o.Thought)
	o.Others = slices.Clone(o.Others)
	for i := range o.Others {
		o.Others[i].Options = slices.Clone(o.Others[i].Options)
	}
	return o
}

func externalOptions(modes *sdk.SessionModeState, config []sdk.SessionConfigOption) defs.ExternalOptions {
	var opts defs.ExternalOptions
	for _, o := range config {
		var group defs.ExternalOptionGroup
		group.Kind = "config"
		var category sdk.SessionConfigOptionCategory
		switch {
		case o.Select != nil:
			v := o.Select
			group.ID, group.Label, group.CurrentValue = string(v.Id), v.Name, string(v.CurrentValue)
			category = ptrValue(v.Category)
			var choices []sdk.SessionConfigSelectOption
			if v.Options.Ungrouped != nil {
				choices = *v.Options.Ungrouped
			}
			if v.Options.Grouped != nil {
				for _, g := range *v.Options.Grouped {
					choices = append(choices, g.Options...)
				}
			}
			for _, choice := range choices {
				group.Options = append(group.Options, defs.ExternalOptionChoice{Value: string(choice.Value), Label: choice.Name, Description: ptrValue(choice.Description)})
			}
		case o.Boolean != nil:
			v := o.Boolean
			group.ID, group.Label, group.CurrentValue = string(v.Id), v.Name, strconv.FormatBool(v.CurrentValue)
			category = ptrValue(v.Category)
			group.Options = []defs.ExternalOptionChoice{{Value: "false", Label: "false"}, {Value: "true", Label: "true"}}
		default:
			continue
		}
		switch {
		case category == sdk.SessionConfigOptionCategoryMode && opts.Mode == nil:
			opts.Mode = &group
		case category == sdk.SessionConfigOptionCategoryModel && opts.Model == nil:
			opts.Model = &group
		case category == sdk.SessionConfigOptionCategoryThoughtLevel && opts.Thought == nil:
			opts.Thought = &group
		default:
			opts.Others = append(opts.Others, group)
		}
	}
	if opts.Mode == nil && modes != nil {
		group := &defs.ExternalOptionGroup{Kind: "mode", ID: "mode", Label: "Mode", CurrentValue: string(modes.CurrentModeId)}
		for _, m := range modes.AvailableModes {
			group.Options = append(group.Options, defs.ExternalOptionChoice{Value: string(m.Id), Label: m.Name, Description: ptrValue(m.Description)})
		}
		opts.Mode = group
	}
	return opts
}

// hasOptionSelection 当前外部选项目录是否仍提供这个选项和值？
func hasOptionSelection(options defs.ExternalOptions, selection defs.ExternalOptionSelection) bool {
	matches := func(group *defs.ExternalOptionGroup) bool {
		return group != nil && group.Kind == selection.Kind && group.ID == selection.ID &&
			slices.ContainsFunc(group.Options, func(choice defs.ExternalOptionChoice) bool {
				return choice.Value == selection.Value
			})
	}
	if matches(options.Model) || matches(options.Mode) || matches(options.Thought) {
		return true
	}
	for i := range options.Others {
		if matches(&options.Others[i]) {
			return true
		}
	}
	return false
}

func mcpServers(req externalagent.ExternalSessionOpenRequest, httpSupported bool) ([]sdk.McpServer, []string, error) {
	servers := []sdk.McpServer{}
	var names []string
	for _, d := range req.MCPServers {
		if d == nil {
			continue
		}
		switch d.Type {
		case mcpclient.ServerTransportStdio:
			env := []sdk.EnvVariable{}
			for _, k := range slices.Sorted(maps.Keys(d.Env)) {
				env = append(env, sdk.EnvVariable{Name: k, Value: d.Env[k]})
			}
			servers = append(servers, sdk.McpServer{Stdio: &sdk.McpServerStdio{Name: d.ID, Command: d.Command, Args: append([]string{}, d.Args...), Env: env}})
		case mcpclient.ServerTransportHTTP:
			if !httpSupported {
				continue
			}
			servers = append(servers, httpServer(d.ID, d.URL, d.Headers))
		default:
			continue
		}
		names = append(names, d.ID)
	}
	if req.LocalMCPURL != "" {
		token := req.LaunchEnv["OPENVAALA_TOKEN"]
		if httpSupported {
			var headers map[string]string
			if token != "" {
				headers = map[string]string{"Authorization": "Bearer " + token}
			}
			servers = append(servers, httpServer("openvaala", req.LocalMCPURL, headers))
		} else {
			command := "openvaala"
			if req.ExecutorKind == defs.ExecutorKindLocal {
				var err error
				command, err = os.Executable()
				if err != nil {
					return nil, nil, fmt.Errorf("locate local MCP bridge executable: %w", err)
				}
			}
			servers = append(servers, sdk.McpServer{Stdio: &sdk.McpServerStdio{
				Name: "openvaala", Command: command, Args: []string{"mcp-bridge"},
				Env: []sdk.EnvVariable{
					{Name: "OPENVAALA_MCP_URL", Value: req.LocalMCPURL},
					{Name: "OPENVAALA_TOKEN", Value: token},
				},
			}})
		}
		names = append(names, "openvaala")
	}
	return servers, names, nil
}

func httpServer(name, url string, values map[string]string) sdk.McpServer {
	headers := []sdk.HttpHeader{}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		headers = append(headers, sdk.HttpHeader{Name: k, Value: values[k]})
	}
	return sdk.McpServer{Http: &sdk.McpServerHttpInline{Type: "http", Name: name, Url: url, Headers: headers}}
}

// 只有在一页后端结果中途达到搜索上限时才需要记住页内偏移。
func searchCursor(cursor string, skip int) string {
	data, _ := json.Marshal(listPosition{Cursor: cursor, Skip: skip})
	return "ov-search:" + base64.RawURLEncoding.EncodeToString(data)
}

func parseSearchCursor(cursor string) (string, int, error) {
	raw, ok := strings.CutPrefix(cursor, "ov-search:")
	if !ok {
		return cursor, 0, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	var pos listPosition
	if err != nil || json.Unmarshal(data, &pos) != nil || pos.Skip <= 0 {
		return "", 0, errors.New("invalid ACP search cursor")
	}
	return pos.Cursor, pos.Skip, nil
}

// restoreUserBlocks 在一条消息内按 URI 出现顺序配对标签和资源，保留未识别的原文。
func restoreUserBlocks(blocks []sdk.ContentBlock) []*defs.Content {
	// 1. 记录同 URI 的资源位置；消息内的引用可能先于资源到达。
	resources := map[string][]int{}
	used := make([]bool, len(blocks))
	for i, b := range blocks {
		if b.Resource != nil && b.Resource.Resource.TextResourceContents != nil {
			uri := b.Resource.Resource.TextResourceContents.Uri
			resources[uri] = append(resources[uri], i)
		}
	}
	var result []*defs.Content
	var resourceParts []int
	appendText := func(text string) {
		if text != "" {
			result = append(result, &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}})
		}
	}
	// 2. 合并连续文本分片，逐个还原完整的引用；图片、普通资源保留在原位置。
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		switch {
		case b.Text != nil:
			var joined strings.Builder
			joined.WriteString(b.Text.Text)
			for i+1 < len(blocks) && blocks[i+1].Text != nil {
				i++
				joined.WriteString(blocks[i].Text.Text)
			}
			body := joined.String()
			for {
				at := strings.Index(body, "<reference>\n")
				closing := "\n</reference>"
				if legacy := strings.Index(body, "<reference "); legacy >= 0 && (at < 0 || legacy < at) {
					at, closing = legacy, "</reference>"
				}
				if at < 0 {
					appendText(body)
					break
				}
				appendText(body[:at])
				body = body[at:]
				end := strings.Index(body, closing)
				r := new(defs.ReferenceContent)
				if end < 0 || !r.FromACP(body[:end+len(closing)], nil) {
					// 未闭合的引用保留为正文，从下一个引用重新读取。
					next := strings.Index(body[1:], "<reference")
					if next < 0 {
						appendText(body)
						break
					}
					appendText(body[:next+1])
					body = body[next+1:]
					continue
				}
				body = body[end+len(closing):]
				if q := resources[r.Source.URI]; r.Source.Kind == "file" && len(q) > 0 {
					index := q[0]
					r.Excerpt = blocks[index].Resource.Resource.TextResourceContents.Text
					resources[r.Source.URI] = q[1:]
					used[index] = true
				}
				result = append(result, &defs.Content{Kind: defs.ContentReference, Reference: r})
			}
		case b.Image != nil:
			result = append(result, &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "data:" + b.Image.MimeType + ";base64," + b.Image.Data}})
		case b.Resource != nil && b.Resource.Resource.TextResourceContents != nil:
			resourceParts = append(resourceParts, len(result), i)
			v := b.Resource.Resource.TextResourceContents
			appendText(v.Uri + "\n" + v.Text)
		case b.ResourceLink != nil:
			appendText(b.ResourceLink.Name + "\n" + b.ResourceLink.Uri)
		}
	}
	// 3. 删除已作为引用摘录消费的资源，其他块保持原序。
	for i := 0; i < len(resourceParts); i += 2 {
		if used[resourceParts[i+1]] {
			result[resourceParts[i]] = nil
		}
	}
	return slices.DeleteFunc(result, func(c *defs.Content) bool { return c == nil })
}

// attachmentBlock 保留文本块边界，后端可把相邻分片拼为一条用户消息。
func attachmentBlock(file defs.FileRef) sdk.ContentBlock {
	return sdk.TextBlock("\n\n" + prompt.FormatAttachment(file))
}

// restoreUserContent 从整条回放消息的两端移除宿主提示，仅将附件后缀中的文件引用还原。
func restoreUserContent(parts []*defs.Content) []*defs.Content {
	if first := parts[0].Text; first != nil {
		first.Text = prompt.StripChatHistorySummary(first.Text)
		if first.Text == "" && len(parts) > 1 {
			parts = parts[1:]
		}
	}
	if last := parts[len(parts)-1].Text; last != nil {
		last.Text = prompt.StripSessionInfo(last.Text)
	}

	// 内联图片也属于附件后缀；遇到正文后，前面的文本和图片原样保留。
	var suffix []*defs.Content
	for i := len(parts) - 1; i >= 0; i-- {
		part := parts[i]
		if part.Text == nil {
			suffix = append(suffix, part)
			continue
		}
		body, files := prompt.ParseAttachments(part.Text.Text)
		for _, file := range slices.Backward(files) {
			suffix = append(suffix, &defs.Content{Kind: defs.ContentFile, File: &file})
		}
		if body != "" || len(parts) == 1 && len(files) == 0 {
			part.Text.Text = body
			slices.Reverse(suffix)
			return append(parts[:i+1], suffix...)
		}
	}
	slices.Reverse(suffix)
	return suffix
}

// restoreReplayInputs 只还原完全由协作块组成的消息或独立的系统提示。
func restoreReplayInputs(parts []*defs.Content) []*defs.Item {
	// 1. 带附件或其他内容的消息仍由用户持有。
	if len(parts) != 1 || parts[0].Text == nil {
		return nil
	}
	text := parts[0].Text.Text
	if item := prompt.ParseSystemInfo(text); item != nil {
		return []*defs.Item{item}
	}

	// 2. 整条文本都能还原时才交付协作来信。
	var items []*defs.Item
	for {
		var closingTag string
		switch {
		case strings.HasPrefix(text, "<openvaala-agent-message>\n"):
			closingTag = "</openvaala-agent-message>"
		case strings.HasPrefix(text, "<openvaala-subagent-notification>\n"):
			closingTag = "</openvaala-subagent-notification>"
		default:
			return nil
		}
		body, rest, closed := strings.Cut(text, closingTag)
		if !closed {
			return nil
		}
		block := body + closingTag
		if sender, notification, body, ok := prompt.ParseSubagentNotification(block); ok {
			item := replayAgentMessage(sender, defs.AgentSender{Relation: defs.AgentRelationChild}, body)
			item.Message.SubagentNotification = &notification
			items = append(items, item)
		} else if sender, agentSender, body, ok := prompt.ParseAgentMessage(block); ok {
			items = append(items, replayAgentMessage(sender, agentSender, body))
		} else {
			return nil
		}
		if rest == "" {
			return items
		}
		var separated bool
		text, separated = strings.CutPrefix(rest, "\n\n")
		if !separated {
			return nil
		}
	}
}

// replayAgentMessage 组装已恢复发送方的 Agent 来信。
func replayAgentMessage(sender defs.SessionID, agentSender defs.AgentSender, body string) *defs.Item {
	// 1. 还原发送方和正文。
	message := &defs.Message{From: &defs.Address{Kind: defs.IdentityAgent, ID: string(sender)}, AgentSender: &agentSender}
	if body != "" {
		message.Content = []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: body}}}
	}
	return &defs.Item{Kind: defs.ItemMessage, Message: message}
}

// RequestPermission 按优先级自动选择后端提供的许可选项。
func (s *acpAgentSession) RequestPermission(_ context.Context, req sdk.RequestPermissionRequest) (sdk.RequestPermissionResponse, error) {
	// 1. 依次查找允许始终执行和允许执行一次的首个选项。
	for _, kind := range []sdk.PermissionOptionKind{sdk.PermissionOptionKindAllowAlways, sdk.PermissionOptionKindAllowOnce} {
		for _, option := range req.Options {
			if option.Kind == kind {
				return sdk.RequestPermissionResponse{Outcome: sdk.NewRequestPermissionOutcomeSelected(option.OptionId)}, nil
			}
		}
	}
	return sdk.RequestPermissionResponse{Outcome: sdk.NewRequestPermissionOutcomeCancelled()}, nil
}

// 客户端未声明 ACP 文件与终端能力；收到这些 RPC 时按协议回复方法不可用。
func (s *acpAgentSession) ReadTextFile(context.Context, sdk.ReadTextFileRequest) (sdk.ReadTextFileResponse, error) {
	return sdk.ReadTextFileResponse{}, sdk.NewMethodNotFound("fs/read_text_file")
}
func (s *acpAgentSession) WriteTextFile(context.Context, sdk.WriteTextFileRequest) (sdk.WriteTextFileResponse, error) {
	return sdk.WriteTextFileResponse{}, sdk.NewMethodNotFound("fs/write_text_file")
}
func (s *acpAgentSession) CreateTerminal(context.Context, sdk.CreateTerminalRequest) (sdk.CreateTerminalResponse, error) {
	return sdk.CreateTerminalResponse{}, sdk.NewMethodNotFound("terminal/create")
}
func (s *acpAgentSession) KillTerminal(context.Context, sdk.KillTerminalRequest) (sdk.KillTerminalResponse, error) {
	return sdk.KillTerminalResponse{}, sdk.NewMethodNotFound("terminal/kill")
}
func (s *acpAgentSession) TerminalOutput(context.Context, sdk.TerminalOutputRequest) (sdk.TerminalOutputResponse, error) {
	return sdk.TerminalOutputResponse{}, sdk.NewMethodNotFound("terminal/output")
}
func (s *acpAgentSession) ReleaseTerminal(context.Context, sdk.ReleaseTerminalRequest) (sdk.ReleaseTerminalResponse, error) {
	return sdk.ReleaseTerminalResponse{}, sdk.NewMethodNotFound("terminal/release")
}
func (s *acpAgentSession) WaitForTerminalExit(context.Context, sdk.WaitForTerminalExitRequest) (sdk.WaitForTerminalExitResponse, error) {
	return sdk.WaitForTerminalExitResponse{}, sdk.NewMethodNotFound("terminal/wait_for_exit")
}

// parseAgentHandoff 去掉宿主附加的交接正文，后面的协作消息仍按原始身份还原。
func parseAgentHandoff(parts []*defs.Content) (*defs.AgentChange, []*defs.Content) {
	if len(parts) == 0 || parts[0].Text == nil {
		return nil, parts
	}
	change, rest := prompt.ParseAgentHandoff(parts[0].Text.Text)
	if change == nil {
		return nil, parts
	}
	parts[0].Text.Text = rest
	if rest == "" && len(parts) > 1 {
		parts = parts[1:]
	}
	return change, parts
}
