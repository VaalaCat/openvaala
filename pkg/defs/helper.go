package defs

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/VaalaCat/llmkit"
)

// GetPathStyle 返回执行器使用的路径写法。
func (d *ExecutorDefinition) GetPathStyle() PathStyle {
	// 1. 本机与 serve 使用相同的路径写法；其他内置执行器使用 POSIX 路径。
	if d.Kind == ExecutorKindEnvd && d.EnvdPathStyle != "" {
		return d.EnvdPathStyle
	}
	if d.Kind == ExecutorKindLocal && runtime.GOOS == "windows" {
		return PathStyleWindows
	}
	return PathStylePOSIX
}

// IsSameSession 两条 Session 记录的字段是否相同？
func IsSameSession(a, b Session) bool {
	// 1. 比较记录字段、外部恢复信息与标签内容。
	return a.ID == b.ID && a.UpdatedAt == b.UpdatedAt && a.ConversationID == b.ConversationID &&
		a.AgentName == b.AgentName && a.TaskName == b.TaskName && a.ParentSessionID == b.ParentSessionID &&
		a.ParentTurnID == b.ParentTurnID && a.ParentCallID == b.ParentCallID && a.Model == b.Model &&
		reflect.DeepEqual(a.AgentHandoff, b.AgentHandoff) && reflect.DeepEqual(a.External, b.External) && maps.Equal(a.Labels, b.Labels) && a.Background == b.Background &&
		a.DetachedConversationID == b.DetachedConversationID && a.DetachedFromConversationID == b.DetachedFromConversationID &&
		a.DetachedFromSessionID == b.DetachedFromSessionID && a.SuppressFinishReport == b.SuppressFinishReport
}

// WithDetachOriginHint 在转出会话的协作越界错误中说明原对话的操作范围。
func (s Session) WithDetachOriginHint(err error) error {
	if s.DetachedFromConversationID == "" {
		return err
	}
	return fmt.Errorf("%w. This session was detached from conversation %s and can no longer operate on sessions there.", err, s.DetachedFromConversationID)
}

// Clone 复制 ACP 命令及其参数和环境变量。
func (command *ACPCommand) Clone() *ACPCommand {
	// 1. 复制启动配置，未配置时返回 nil。
	if command == nil {
		return nil
	}
	return &ACPCommand{
		Command: command.Command, Args: slices.Clone(command.Args), Env: maps.Clone(command.Env),
		ParamOverwrite:          cloneACPParams(command.ParamOverwrite),
		EphemeralParamOverwrite: cloneACPParams(command.EphemeralParamOverwrite),
	}
}

func cloneACPParams(params map[string]map[string]any) map[string]map[string]any {
	copy := maps.Clone(params)
	for method, fields := range copy {
		copy[method] = cloneACPValue(fields).(map[string]any)
	}
	return copy
}

func cloneACPValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		copy := maps.Clone(v)
		for k, item := range v {
			copy[k] = cloneACPValue(item)
		}
		return copy
	case []any:
		copy := slices.Clone(v)
		for i, item := range v {
			copy[i] = cloneACPValue(item)
		}
		return copy
	default:
		return value
	}
}

// TruncateConversationTitle 截取对话标题，最多保留 256 个 Unicode 字符。
func TruncateConversationTitle(title string) string {
	// 1. 按 Unicode 字符遍历标题，超过 256 个字符时在对应字节位置截断。
	const titleRuneLimit = 256
	count := 0
	for index := range title {
		if count == titleRuneLimit {
			return title[:index]
		}
		count++
	}
	return title
}

// IsConversationMessage 根 Session 的这条 Item 计入对话消息数吗？
func IsConversationMessage(item *Item) bool {
	// 1. 只计用户消息和带 ModelCallID 的 Agent 回复；不检查 From.ID，复制历史也计入。
	if item.Kind != ItemMessage || item.Message == nil || item.Message.From == nil {
		return false
	}
	from := item.Message.From
	return from.Kind == IdentityUser || (from.Kind == IdentityAgent && item.ModelCallID != "")
}

// toolCallFromLLMKit 检查模型工具调用并转换为 ToolCall。
func toolCallFromLLMKit(modelCall *llmkit.ToolCall) (*ToolCall, error) {
	// 1. 要求调用 ID 和工具名非空，再转换完整调用。
	if modelCall == nil || modelCall.ID == "" || modelCall.Name == "" {
		return nil, fmt.Errorf("tool call requires a call ID and name")
	}
	call := &ToolCall{}
	call.FromLLMKit(modelCall)
	return call, nil
}

// GetItemIDs 按输入顺序取出 Item ID。
func GetItemIDs(items []*Item) []ItemID {
	// 1. 逐项提取 ID。
	ids := make([]ItemID, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	return ids
}

// CloneItems 深拷贝切片和每条 Item，保留 nil 切片和 nil 元素。
func CloneItems(items []*Item) []*Item {
	copies := slices.Clone(items)
	for i, item := range copies {
		copies[i] = item.Clone()
	}
	return copies
}

// Clone 复制 Item 及全部载荷。
func (item *Item) Clone() *Item {
	// 1. nil 返回 nil，否则复制 Item 身份、时间和种类，逐项复制全部载荷。
	if item == nil {
		return nil
	}
	var usage *TurnContextUsage
	if item.ModelCallUsage != nil {
		report := *item.ModelCallUsage
		usage = &report
	}
	return &Item{
		ID:                   item.ID,
		UpdatedAt:            item.UpdatedAt,
		TurnID:               item.TurnID,
		ModelCallID:          item.ModelCallID,
		ModelCallResult:      item.ModelCallResult,
		ModelCallUsage:       usage,
		Kind:                 item.Kind,
		Message:              item.Message.Clone(),
		Reasoning:            item.Reasoning.Clone(),
		ToolCall:             item.ToolCall.Clone(),
		ToolResult:           item.ToolResult.Clone(),
		ModelError:           item.ModelError.Clone(),
		ContextSummary:       item.ContextSummary.Clone(),
		SessionFork:          item.SessionFork.Clone(),
		AgentChange:          item.AgentChange.Clone(),
		ModelChange:          item.ModelChange.Clone(),
		ExecutorsChange:      item.ExecutorsChange.Clone(),
		SkillInstruction:     item.SkillInstruction.Clone(),
		AgentsInstruction:    item.AgentsInstruction.Clone(),
		MemoryIndex:          item.MemoryIndex.Clone(),
		ClientInstruction:    item.ClientInstruction.Clone(),
		HookRun:              item.HookRun.Clone(),
		HandedOffInputItemID: item.HandedOffInputItemID,
	}
}

// Clone 复制上下文摘要。
func (summary *ContextSummary) Clone() *ContextSummary {
	// 1. nil 返回 nil，否则复制摘要的全部字段。
	if summary == nil {
		return nil
	}
	copy := *summary
	return &copy
}

// Clone 复制消息及其内容。
func (message *Message) Clone() *Message {
	// 1. nil 返回 nil，否则复制内容列表及各项载荷，再复制地址、发送方和子 Agent 通知。
	if message == nil {
		return nil
	}
	contents := slices.Clone(message.Content)
	for index := range contents {
		contents[index] = contents[index].Clone()
	}
	return &Message{
		From:                 message.From.Clone(),
		To:                   message.To.Clone(),
		Content:              contents,
		AgentSender:          message.AgentSender.Clone(),
		SubagentNotification: message.SubagentNotification.Clone(),
	}
}

// Clone 复制消息内容。
func (content *Content) Clone() *Content {
	// 1. 复制内容种类及各类载荷。
	if content == nil {
		return nil
	}
	cloned := &Content{
		Kind:  content.Kind,
		Text:  content.Text.Clone(),
		Image: content.Image.Clone(),
	}
	if content.Reference != nil {
		ref := *content.Reference
		if ref.Source.Location != nil {
			location := *ref.Source.Location
			ref.Source.Location = &location
		}
		if ref.Source.BrowserElement != nil {
			element := *ref.Source.BrowserElement
			ref.Source.BrowserElement = &element
		}
		cloned.Reference = &ref
	}
	if content.File != nil {
		file := *content.File
		cloned.File = &file
	}
	return cloned
}

// Clone 复制文本内容。
func (content *TextContent) Clone() *TextContent {
	// 1. nil 返回 nil，否则复制文本和附带材料标记。
	if content == nil {
		return nil
	}
	return &TextContent{
		Text:      content.Text,
		IsContext: content.IsContext,
	}
}

// Clone 复制图片内容。
func (content *ImageContent) Clone() *ImageContent {
	// 1. nil 返回 nil，否则复制图片来源和说明。
	if content == nil {
		return nil
	}
	return &ImageContent{
		DataURL: content.DataURL,
		Alt:     content.Alt,
	}
}

// GetDataURLParts 拆分 base64 data URL，返回 MIME 类型、数据和是否匹配。
func (image *ImageContent) GetDataURLParts() (mimeType, data string, isDataURL bool) {
	// 1. 依次检查 data:、逗号、;base64 和非空 MIME 类型，不是 base64 data URL 时返回空值和 false。
	rest, found := strings.CutPrefix(image.DataURL, "data:")
	if !found {
		return "", "", false
	}
	header, data, found := strings.Cut(rest, ",")
	if !found {
		return "", "", false
	}
	mimeType, found = strings.CutSuffix(header, ";base64")
	if !found || mimeType == "" {
		return "", "", false
	}
	return mimeType, data, true
}

// Clone 复制模型推理。
func (reasoning *Reasoning) Clone() *Reasoning {
	// 1. nil 返回 nil，否则复制状态和加密内容，分别复制正文、摘要和原始 JSON 切片。
	if reasoning == nil {
		return nil
	}
	return &Reasoning{
		Status:    reasoning.Status,
		Summary:   slices.Clone(reasoning.Summary),
		Content:   slices.Clone(reasoning.Content),
		Encrypted: reasoning.Encrypted,
		RawJSON:   slices.Clone(reasoning.RawJSON),
	}
}

// Clone 复制工具定义。
func (definition *ToolDefinition) Clone() *ToolDefinition {
	// 1. nil 返回 nil，否则复制工具名、描述及所属 MCP server，另行复制参数 schema。
	if definition == nil {
		return nil
	}
	return &ToolDefinition{
		Name:          definition.Name,
		Description:   definition.Description,
		InputSchema:   slices.Clone(definition.InputSchema),
		MCPServerID:   definition.MCPServerID,
		CodeModeUsage: definition.CodeModeUsage,
	}
}

// Clone 复制工具调用。
func (call *ToolCall) Clone() *ToolCall {
	// 1. nil 返回 nil，否则复制调用 ID、工具名、参数、状态和厂商数据。
	if call == nil {
		return nil
	}
	return &ToolCall{
		CallID:       call.CallID,
		Name:         call.Name,
		Arguments:    call.Arguments,
		Status:       call.Status,
		ProviderData: CloneToolCallProviderData(call.ProviderData),
	}
}

// CloneToolCallProviderData 深拷贝工具调用的厂商数据。
func CloneToolCallProviderData(data *llmkit.ToolCallProviderData) *llmkit.ToolCallProviderData {
	// 1. nil 返回 nil，否则复制协议、模型名列表和每个原生字段的 JSON 字节。
	if data == nil {
		return nil
	}
	cloned := &llmkit.ToolCallProviderData{
		Protocol: data.Protocol,
		Models:   slices.Clone(data.Models),
	}
	if data.Fields != nil {
		cloned.Fields = make(map[string]json.RawMessage, len(data.Fields))
		for key, value := range data.Fields {
			cloned.Fields[key] = slices.Clone(value)
		}
	}
	return cloned
}

// Clone 复制工具结果。
func (result *ToolResult) Clone() *ToolResult {
	// 1. nil 返回 nil，否则复制内容字节、图片列表及各张图片，再复制错误和其余字段。
	if result == nil {
		return nil
	}
	images := slices.Clone(result.Images)
	for index := range images {
		images[index] = images[index].Clone()
	}
	return &ToolResult{
		CallID:    result.CallID,
		Executor:  result.Executor,
		Content:   slices.Clone(result.Content),
		Images:    images,
		Error:     result.Error.Clone(),
		Truncated: result.Truncated,
		Notice:    result.Notice,
	}
}

// Clone 复制工具错误。
func (toolError *ToolError) Clone() *ToolError {
	// 1. nil 返回 nil，否则复制工具错误码和错误消息。
	if toolError == nil {
		return nil
	}
	return &ToolError{
		Code:    toolError.Code,
		Message: toolError.Message,
	}
}

// Clone 复制模型错误。
func (modelError *ModelError) Clone() *ModelError {
	// 1. nil 返回 nil，否则复制模型错误码和错误消息。
	if modelError == nil {
		return nil
	}
	return &ModelError{
		Code:    modelError.Code,
		Message: modelError.Message,
	}
}

// validateMessageRole 检查普通消息的模型角色。
func validateMessageRole(role llmkit.Role) error {
	// 1. 接受 user、assistant、system 和 developer，其他角色返回错误。
	switch role {
	case llmkit.RoleUser, llmkit.RoleAssistant, llmkit.RoleSystem, llmkit.RoleDeveloper:
		return nil
	default:
		return fmt.Errorf("unsupported message role %q", role)
	}
}

// Clone 复制消息地址。
func (address *Address) Clone() *Address {
	// 1. nil 返回 nil，否则复制地址种类和 ID。
	if address == nil {
		return nil
	}
	return &Address{
		Kind: address.Kind,
		ID:   address.ID,
	}
}

// Clone 复制分叉标记。
func (fork *SessionFork) Clone() *SessionFork {
	// 1. nil 返回 nil，否则复制来源对话、Session 和结束序号。
	if fork == nil {
		return nil
	}
	cloned := *fork
	return &cloned
}

// Clone 复制 Agent 切换记录及可选的交接正文。
func (change *AgentChange) Clone() *AgentChange {
	if change == nil {
		return nil
	}
	copy := *change
	if change.HandoffSummary != nil {
		text := *change.HandoffSummary
		copy.HandoffSummary = &text
	}
	return &copy
}

// Clone 复制模型切换记录。
func (change *ModelChange) Clone() *ModelChange {
	// 1. nil 返回 nil，否则复制切换前后的模型选择。
	if change == nil {
		return nil
	}
	cloned := *change
	return &cloned
}

// Clone 复制 Executor 切换记录。
func (change *ExecutorsChange) Clone() *ExecutorsChange {
	// 1. nil 返回 nil，否则分别复制切换前后的 Executor 列表。
	if change == nil {
		return nil
	}
	return &ExecutorsChange{
		PreviousExecutors: slices.Clone(change.PreviousExecutors),
		Executors:         slices.Clone(change.Executors),
	}
}

// GetDetails 按种类列出 Executor 列表的变化。
func (change *ExecutorsChange) GetDetails() ExecutorsChangeDetails {
	// 1. 前后列表的首项都是稳定 Executor 时，比较默认 Executor 的 ID。
	var details ExecutorsChangeDetails
	if len(change.PreviousExecutors) > 0 && len(change.Executors) > 0 &&
		!change.PreviousExecutors[0].IsDynamic && !change.Executors[0].IsDynamic &&
		change.PreviousExecutors[0].ID != change.Executors[0].ID {
		details.NewDefault = &change.Executors[0]
		details.PreviousDefaultID = change.PreviousExecutors[0].ID
	}
	// 2. 按 ID 找出已移除的 Executor。
	for _, previous := range change.PreviousExecutors {
		if !slices.ContainsFunc(change.Executors, func(current TurnExecutor) bool { return current.ID == previous.ID }) {
			details.Removed = append(details.Removed, previous)
		}
	}
	// 3. 按 ID 找出新增和目录变化，新默认及其目录不再重复列入。
	for index, current := range change.Executors {
		if details.NewDefault != nil && index == 0 {
			continue
		}
		previousIndex := slices.IndexFunc(change.PreviousExecutors, func(previous TurnExecutor) bool { return previous.ID == current.ID })
		switch {
		case previousIndex < 0:
			details.Added = append(details.Added, current)
		case change.PreviousExecutors[previousIndex].WorkspaceDirectory != current.WorkspaceDirectory:
			details.DirectoryChanges = append(details.DirectoryChanges, ExecutorDirectoryChange{
				ID:                current.ID,
				PreviousDirectory: change.PreviousExecutors[previousIndex].WorkspaceDirectory,
				Directory:         current.WorkspaceDirectory,
			})
		}
	}
	return details
}

// IsEmpty 是否没有默认切换、增减或目录变化？
func (details ExecutorsChangeDetails) IsEmpty() bool {
	// 1. 检查四类明细是否都为空？
	return details.NewDefault == nil && len(details.Removed) == 0 && len(details.Added) == 0 && len(details.DirectoryChanges) == 0
}

// Clone 复制 Agent 消息发送方。
func (sender *AgentSender) Clone() *AgentSender {
	// 1. nil 返回 nil，否则复制 Agent 消息发送方的全部字段。
	if sender == nil {
		return nil
	}
	cloned := *sender
	return &cloned
}

// Clone 复制子 Agent 通知。
func (notification *SubagentNotification) Clone() *SubagentNotification {
	// 1. nil 返回 nil，否则复制子 Agent 通知的全部字段。
	if notification == nil {
		return nil
	}
	cloned := *notification
	return &cloned
}

// SelectContextHistoryItems 从正序历史里选出发给模型的上下文：最新摘要和它没覆盖的 Item。
func SelectContextHistoryItems(items []*Item) ([]*Item, error) {
	// 1. 只在最后一次跨端交接之后查找摘要。
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].IsAgentHandoff() {
			items = items[i:]
			break
		}
	}
	// 找到最新的分叉标记和最新的摘要。
	forkIndex, summaryIndex := -1, -1
	for i, item := range items {
		switch item.Kind {
		case ItemSessionFork:
			forkIndex = i
		case ItemContextSummary:
			summaryIndex = i
		}
	}
	// 2. 外部历史作为首条摘要，从它之后开始取；本地压缩摘要按覆盖范围选正文，找不到覆盖位置时只接受继承的摘要。
	start := 0
	var result []*Item
	if summaryIndex >= 0 {
		summary := items[summaryIndex]
		boundary := -1
		for i := summaryIndex - 1; i >= 0; i-- {
			if items[i].ID == summary.ContextSummary.CoveredThroughItemID && items[i].Kind != ItemSessionFork && items[i].Kind != ItemContextSummary {
				boundary = i
				break
			}
		}
		if boundary < 0 {
			if forkIndex < summaryIndex && !(summaryIndex == 0 && summary.IsImportedContextSummary()) {
				return nil, fmt.Errorf("context summary %q has missing boundary %q", summary.ID, summary.ContextSummary.CoveredThroughItemID)
			}
			start = summaryIndex + 1
		} else {
			start = boundary + 1
		}
		result = append(result, summary.Clone())
	}
	// 3. 收集失败的模型调用，复制起点之后的 Item，跳过分叉标记、其他摘要和失败模型调用的全部 Item。
	failedModelCalls := make(map[ModelCallID]bool)
	for _, item := range items {
		if item.Kind == ItemModelError {
			failedModelCalls[item.ModelCallID] = true
		}
	}
	for _, item := range items[start:] {
		if item.Kind != ItemSessionFork && item.Kind != ItemContextSummary && item.Kind != ItemModelCallResult && !failedModelCalls[item.ModelCallID] {
			result = append(result, item.Clone())
		}
	}
	// 4. 去掉最近一次模型切换或思考拒收标记之前的推理。
	return dropReasoningBeforeReset(result), nil
}

// dropReasoningBeforeReset 原地移除最后一个模型切换或思考拒收标记之前的推理 Item。
func dropReasoningBeforeReset(items []*Item) []*Item {
	// 1. 定位最后一个重置点。
	resetIndex := -1
	for index, item := range items {
		if item.Kind == ItemAgentChange || item.Kind == ItemModelChange || item.Kind == ItemEncryptedReasoningRejected {
			resetIndex = index
		}
	}
	if resetIndex < 0 {
		return items
	}
	// 2. 保留其余 Item，复用输入切片。
	kept := items[:0]
	for index, item := range items {
		if index < resetIndex && item.Kind == ItemReasoning {
			continue
		}
		kept = append(kept, item)
	}
	return kept
}

// Clone 复制 Skill 指令。
func (instruction *SkillInstruction) Clone() *SkillInstruction {
	// 1. nil 返回 nil，否则复制 Skill 指令的全部字段。
	if instruction == nil {
		return nil
	}
	copy := *instruction
	return &copy
}

// Clone 复制 AGENTS.md 指令。
func (instruction *AgentsInstruction) Clone() *AgentsInstruction {
	// 1. nil 返回 nil，否则复制 AGENTS.md 指令的全部字段。
	if instruction == nil {
		return nil
	}
	copy := *instruction
	return &copy
}

// Clone 复制客户端指令。
func (instruction *ClientInstruction) Clone() *ClientInstruction {
	// 1. nil 返回 nil，否则复制客户端指令的全部字段。
	if instruction == nil {
		return nil
	}
	copy := *instruction
	return &copy
}

// Clone 复制记忆目录。
func (index *MemoryIndex) Clone() *MemoryIndex {
	// 1. nil 返回 nil，否则复制记忆目录的全部字段。
	if index == nil {
		return nil
	}
	copy := *index
	return &copy
}

// buildVersion 由构建脚本用 -X github.com/VaalaCat/openvaala/pkg/defs.buildVersion=<版本> 注入。
var buildVersion = "dev"

// GetBuildVersion 返回构建时注入的版本；没注入时取 Go 写进二进制的模块版本，都没有时为 dev。
var GetBuildVersion = sync.OnceValue(func() string {
	// 1. 构建脚本注入过就直接用。
	if buildVersion != "dev" {
		return buildVersion
	}
	// 2. go install ...@v0.2.0 读到 v0.2.0；go run 读到 (devel)，保持 dev。
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return buildVersion
	}
	return info.Main.Version
})

var envdReleaseVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// GetEnvdInstallCommand 返回在桌面所在机器上安装 envd 的单行命令。
func GetEnvdInstallCommand(version string) string {
	// 1. 下载到默认的用户安装目录。
	return `mkdir -p ~/.local/bin && curl -fL -o ~/.local/bin/openvaala-envd ` + getEnvdDownloadURL(version) + ` && chmod +x ~/.local/bin/openvaala-envd`
}

// GetEnvdUpgradeCommand 返回在桌面所在机器上原地替换 envd 的单行命令。
func GetEnvdUpgradeCommand(version, envdPath string) string {
	// 1. 只为正式发布版和无控制字符的绝对路径生成命令。
	if !envdReleaseVersion.MatchString(version) || !strings.HasPrefix(envdPath, "/") || strings.ContainsFunc(envdPath, unicode.IsControl) {
		return ""
	}
	// 2. 在目标旁下载并设置可执行权限，再替换原文件。
	quote := strings.NewReplacer("'", `'\''`, `\`, `'\\'`)
	script := "envd='" + quote.Replace(envdPath) + `'; temp=$(mktemp "$envd.upgrade.XXXXXX") && trap 'rm -f "$temp"' EXIT && curl -fL -o "$temp" ` + getEnvdDownloadURL(version) + ` && chmod +x "$temp" && mv -f "$temp" "$envd"`
	return "sh -c '" + quote.Replace(script) + "'"
}

// getEnvdDownloadURL 生成按发布版本、系统和架构选择的下载地址。
func getEnvdDownloadURL(version string) string {
	// 1. 正式版本下载同名发布包，其他构建使用最新发布包。
	release := "latest/download"
	if envdReleaseVersion.MatchString(version) {
		release = "download/" + version
	}
	return `"https://github.com/VaalaCat/openvaala/releases/` + release + `/openvaala-envd-$(uname -s | tr A-Z a-z)-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')"`
}

// GetEnvdConnectOptions 返回各安装方式的安装和连接命令。
func GetEnvdConnectOptions(version, link string) []ExecutorConnectOption {
	// 1. 正式构建用同版本，开发构建沿用各安装渠道的默认标签。
	asset, docker, module := "latest/download", "alpha", "latest"
	if envdReleaseVersion.MatchString(version) {
		asset, docker, module = "download/"+version, version, version
	}
	// 2. 分别按 sh 和 PowerShell 的写法包住链接。
	sh := "'" + strings.ReplaceAll(link, "'", "'\"'\"'") + "'"
	ps := "'" + strings.ReplaceAll(link, "'", "''") + "'"
	const installed = `~/.local/bin/openvaala-envd envd connect `
	install := GetEnvdInstallCommand(version)
	return []ExecutorConnectOption{
		{Environment: EnvdEnvironmentLinux, InstallCommand: install, ConnectCommand: installed + sh, AutoStartConnectCommand: installed + "--install " + sh},
		{Environment: EnvdEnvironmentMac, InstallCommand: install, ConnectCommand: installed + sh},
		{Environment: EnvdEnvironmentWindows, InstallCommand: `$arch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant(); if ($arch -eq 'x64') { $arch = 'amd64' }; $dir = Join-Path $env:LOCALAPPDATA 'OpenVaala'; New-Item -ItemType Directory -Force $dir | Out-Null; Invoke-WebRequest -Uri "https://github.com/VaalaCat/openvaala/releases/` + asset + `/openvaala-envd-windows-$arch.exe" -OutFile (Join-Path $dir 'openvaala-envd.exe')`, ConnectCommand: `& "$env:LOCALAPPDATA\OpenVaala\openvaala-envd.exe" envd connect ` + ps},
		{Environment: EnvdEnvironmentDocker, ConnectCommand: `docker run -d --name openvaala-envd --restart unless-stopped vaalacat/openvaala:` + docker + ` envd connect ` + sh},
		{Environment: EnvdEnvironmentGo, InstallCommand: `go install github.com/VaalaCat/openvaala/cmd/openvaala-envd@` + module, ConnectCommand: `openvaala-envd envd connect ` + sh},
		{Environment: EnvdEnvironmentOpenVaala, ConnectCommand: `openvaala envd connect ` + sh},
	}
}

const (
	desktopInstallDebian     = "sudo apt update && sudo env DEBIAN_FRONTEND=noninteractive apt install -y xvfb xfce4 xfce4-terminal dbus-x11"
	desktopInstallFedora     = "sudo dnf install -y xorg-x11-server-Xvfb @xfce-desktop-environment xfce4-terminal dbus-x11"
	desktopInstallAlmaLinux9 = "sudo dnf install -y epel-release && sudo dnf install -y xorg-x11-server-Xvfb @Xfce xfce4-terminal dbus-x11"
)

// GetDesktopEnvironmentInstallCommand 按 os-release 的发行版和版本返回虚拟桌面安装命令。
func GetDesktopEnvironmentInstallCommand(release string) string {
	// 1. 读取发行版 ID 和版本，再选择对应的安装命令。
	var id, version string
	for line := range strings.SplitSeq(release, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "ID":
			id = strings.Trim(value, `"'`)
		case "VERSION_ID":
			version = strings.Trim(value, `"'`)
		}
	}
	switch id {
	case "debian", "ubuntu":
		return desktopInstallDebian
	case "fedora":
		return desktopInstallFedora
	case "almalinux":
		major, _, _ := strings.Cut(version, ".")
		if major == "9" {
			return desktopInstallAlmaLinux9
		}
	}
	return ""
}

// IsDesktopEnvironmentInstallCommand 这条命令是否与内置虚拟桌面安装命令完全相同？
func IsDesktopEnvironmentInstallCommand(command string) bool {
	// 1. 只接受与发行版表中一项完全相同的命令。
	return command == desktopInstallDebian || command == desktopInstallFedora || command == desktopInstallAlmaLinux9
}

// Clone 复制 Agent 配置。
func (definition *AgentConfig) Clone() *AgentConfig {
	// 1. nil 原样返回，否则复制模型引用、工具、skill、MCP server 列表和 ACP 启动命令。
	if definition == nil {
		return nil
	}
	clone := &AgentConfig{
		Name:             definition.Name,
		Type:             definition.Type,
		Description:      definition.Description,
		Instructions:     definition.Instructions,
		RootInstructions: definition.RootInstructions,
		Model:            definition.Model.Clone(),
		CompactModel:     definition.CompactModel.Clone(),
		Tools:            slices.Clone(definition.Tools),
		Skills:           slices.Clone(definition.Skills),
		MCPServers:       slices.Clone(definition.MCPServers),
		ACP:              definition.ACP.Clone(),
	}
	if definition.MaxSteps != nil {
		clone.MaxSteps = new(*definition.MaxSteps)
	}
	if definition.CodeMode != nil {
		clone.CodeMode = new(*definition.CodeMode)
	}
	return clone
}

// Clone 复制 Agent 的模型引用。
func (reference *AgentModelConfig) Clone() *AgentModelConfig {
	// 1. nil 原样返回，否则复制 Provider 和模型名。
	if reference == nil {
		return nil
	}
	return &AgentModelConfig{
		Provider: reference.Provider,
		Model:    reference.Model,
	}
}
