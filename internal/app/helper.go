package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/world"
)

func conversationTitle(conv defs.Conversation) string {
	if conv.Title != "" {
		return conv.Title
	}
	return string(conv.ID)
}
func tokenNumber(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// marshalJSONView 把桌面业务值编码成保留字段顺序的 JSON。
func marshalJSONView(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// countOutputLines 返回输出文本显示的行数，末尾的换行不算一行。
func countOutputLines(text string) int {
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return 0
	}
	return strings.Count(text, "\n") + 1
}

// getFirstStringArgument 按 JSON 书写顺序返回工具参数里第一个字符串值；没有字符串参数时返回空。
func getFirstStringArgument(arguments string) string {
	// 1. 逐个键值对读取顶层对象，遇到第一个字符串值即返回。
	decoder := json.NewDecoder(strings.NewReader(arguments))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return ""
	}
	for decoder.More() {
		if _, err := decoder.Token(); err != nil {
			return ""
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return ""
		}
		var text string
		if json.Unmarshal(value, &text) == nil {
			return text
		}
	}
	return ""
}

// getContentImages 按消息内容顺序提取附图。
func getContentImages(content []*defs.Content) []*defs.ImageContent {
	// 1. 跳过非图片内容。
	var images []*defs.ImageContent
	for _, part := range content {
		if part != nil && part.Image != nil {
			images = append(images, part.Image)
		}
	}
	return images
}

func contentText(content []*defs.Content) string {
	var b strings.Builder
	for _, part := range content {
		if part != nil && part.Kind == defs.ContentText && part.Text != nil {
			b.WriteString(part.Text.Text)
		}
	}
	return b.String()
}
func draftText(content []*defs.Content) string {
	var b strings.Builder
	for _, part := range content {
		if isDraftText(part) {
			b.WriteString(part.Text.Text)
		}
	}
	return b.String()
}

// isDraftText 内容是否为用户输入的草稿文本（不含上下文材料）？
func isDraftText(content *defs.Content) bool {
	return content != nil && content.Kind == defs.ContentText && content.Text != nil && !content.Text.IsContext
}

// isContentPresent 内容里是否有非空文本或任何非文本部分？
func isContentPresent(content []*defs.Content) bool {
	for _, part := range content {
		if part != nil && (part.Kind != defs.ContentText || part.Text != nil && strings.TrimSpace(part.Text.Text) != "") {
			return true
		}
	}
	return false
}
func replaceDraftText(content []*defs.Content, text string) []*defs.Content {
	out := make([]*defs.Content, 0, len(content)+1)
	inserted := false
	for _, part := range content {
		if isDraftText(part) {
			if !inserted && text != "" {
				out = append(out, &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}})
			}
			inserted = true
		} else {
			out = append(out, part)
		}
	}
	if !inserted && text != "" {
		out = append([]*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}, out...)
	}
	return out
}
func removeSentContent(content, sent []*defs.Content) []*defs.Content {
	out := []*defs.Content{}
	for _, part := range content {
		remove := false
		if !isDraftText(part) {
			for _, original := range sent {
				if part == original {
					remove = true
					break
				}
			}
		}
		if !remove {
			out = append(out, part)
		}
	}
	text, submitted := draftText(out), draftText(sent)
	if text == submitted {
		text = ""
	} else if strings.TrimSpace(submitted) != "" && strings.HasPrefix(text, submitted) {
		text = strings.TrimLeft(text[len(submitted):], " \t\r\n")
	}
	return replaceDraftText(out, text)
}

// selectOptions 把业务字段的选项值及显示名组成控件选项。
func selectOptions(values, labels []string) []kit.SelectOption {
	// 1. 保留独立值与本地化显示名，不保存选择器状态。
	options := make([]kit.SelectOption, len(values))
	for index, value := range values {
		options[index] = kit.SelectOption{Value: value, Label: labels[index]}
	}
	return options
}

// formatRelativeTime 返回按界面语言本地化的相对时间，例如「刚刚」「3 分钟前」「昨天」；translate 取当前语言的文案。
func formatRelativeTime(updatedAt int64, now time.Time, translate func(string) string) string {
	// 1. 未记录时间时不显示；时钟偏差造成的负值按「刚刚」处理。
	if updatedAt == 0 {
		return ""
	}
	elapsed := now.Sub(time.UnixMilli(updatedAt))
	switch {
	case elapsed < time.Minute:
		return translate("time.just.now")
	case elapsed < time.Hour:
		return fmt.Sprintf(translate("time.minutes.ago"), int(elapsed/time.Minute))
	case elapsed < 24*time.Hour:
		return fmt.Sprintf(translate("time.hours.ago"), int(elapsed/time.Hour))
	case elapsed < 48*time.Hour:
		return translate("time.yesterday")
	case elapsed < 7*24*time.Hour:
		return fmt.Sprintf(translate("time.days.ago"), int(elapsed/(24*time.Hour)))
	case elapsed < 365*24*time.Hour:
		return fmt.Sprintf(translate("time.weeks.ago"), int(elapsed/(7*24*time.Hour)))
	default:
		return fmt.Sprintf(translate("time.years.ago"), int(elapsed/(365*24*time.Hour)))
	}
}

// getConnectionErrorSummary 逐条显示拨号主机及可读原因，原始错误由连接卡片复制。
func (d *Desktop) getConnectionErrorSummary(err error) string {
	// 1. 按拨号时记录的主机显示线路，保留非默认端口。
	if err == nil {
		return ""
	}
	var dialErr *world.PeerDialError
	if !errors.As(err, &dialErr) {
		return d.getDialFailureReason(err)
	}
	lines := []string{d.t("connection.routes.unreachable")}
	for _, failure := range dialErr.Failures {
		host := cmp.Or(failure.Host, d.t("connection.routes.unknownHost"))
		lines = append(lines, fmt.Sprintf(d.t("connection.routes.line"), host, d.getDialFailureReason(failure.Err)))
	}
	return strings.Join(lines, "\n")
}

// getDialFailureReason 返回已知的拨号原因或最内层错误的最后一行。
func (d *Desktop) getDialFailureReason(err error) string {
	// 1. 解开 transport 和 URL 包装；分类时仍可查看完整错误链。
	leaf := err
	for next := errors.Unwrap(leaf); next != nil; next = errors.Unwrap(leaf) {
		leaf = next
	}
	var dns *net.DNSError
	var network net.Error
	switch {
	case leaf.Error() == "net/http: TLS handshake timeout":
		return d.t("connection.routes.tlsTimeout")
	case errors.As(err, &dns):
		return d.t("connection.routes.dns")
	case errors.Is(err, world.ErrChannelVersionMismatch):
		return d.t("connection.routes.version")
	case errors.Is(err, world.ErrPeerUnavailable):
		return d.t("connection.routes.unavailable")
	case errors.Is(err, syscall.ECONNREFUSED):
		return d.t("connection.routes.refused")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return d.t("connection.routes.timeout")
	}
	text := strings.TrimSpace(leaf.Error())
	return text[strings.LastIndexByte(text, '\n')+1:]
}

// getErrorMessage 把后端或连接错误转成本地化的一句说明；没有对应说明时返回通用的「操作失败」，原文由调用方放进详情。
func (d *Desktop) getErrorMessage(err error) string {
	// 1. 先按哨兵错误和超时判断，再按 serve 返回的已知原文判断。
	switch {
	case errors.Is(err, runtimeclient.ErrConnectionLost), errors.Is(err, runtimeclient.ErrClientStopped):
		return d.t("error.connection.lost")
	case errors.Is(err, runtimeclient.ErrUnauthorized):
		return d.t("error.unauthorized")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return d.t("error.timeout")
	case errors.Is(err, runtime.ErrConversationNotFound):
		return d.t("error.conversation.not.found")
	case errors.Is(err, runtime.ErrSessionNotFound):
		return d.t("error.session.not.found")
	case errors.Is(err, session.ErrSessionBusy):
		return d.t("error.session.busy")
	}
	text := err.Error()
	switch {
	case isNoModelError(err):
		return d.t("error.no.model")
	case strings.Contains(text, "executor") && (strings.Contains(text, "not configured") || strings.Contains(text, "not found")):
		return d.t("error.executor.not.found")
	}
	return d.t("error.operation.failed")
}

// isUserMessage Item 是否为用户消息？
func isUserMessage(item *defs.Item) bool {
	return item.Kind == defs.ItemMessage && item.Message != nil && item.Message.From != nil && item.Message.From.Kind == defs.IdentityUser
}

// getFacts 按顺序取出 source 中存在且非空的字段，标签是字段名，值按 %v 格式化。
func getFacts(source map[string]any, keys ...string) []kit.Fact {
	facts := []kit.Fact{}
	for _, key := range keys {
		if value, found := source[key]; found && value != nil {
			facts = append(facts, kit.Fact{Label: key, Value: fmt.Sprint(value)})
		}
	}
	return facts
}

// getSlashQuery 返回光标所在的词去掉前导 / 后、到光标为止的部分；光标所在的词不以 / 开头时 isSlash 为 false。
func getSlashQuery(text string, caret int) (query string, isSlash bool) {
	// 1. 只看光标所在的词，路径里的 a/b 不以 / 开头，不触发。
	start, end := slashWordRange(text, caret)
	if start < 0 {
		return "", false
	}
	runes := []rune(text)
	return string(runes[start+1 : max(start+1, min(end, caret))]), true
}

// getSkillMatches 返回名称或冒号后的短名以 query 开头的技能，不区分大小写，保持目录顺序。
func getSkillMatches(skills []skill.SkillInfo, query string) []skill.SkillInfo {
	// 1. 带命名空间的技能（plugin:name）也能直接输短名匹配。
	query = strings.ToLower(query)
	matches := []skill.SkillInfo{}
	for _, info := range skills {
		name := strings.ToLower(info.Name)
		if strings.HasPrefix(name, query) || strings.HasPrefix(name[strings.Index(name, ":")+1:], query) {
			matches = append(matches, info)
		}
	}
	return matches
}

// insertSlashSkillAt 把光标所在的斜杠词换成 /name 加一个空格，保留后续正文，返回新文本和补全后的光标位置。
func insertSlashSkillAt(text, name string, caret int) (string, int) {
	// 1. 替换光标所在词，保留后续正文并把光标放到补全后的空格后。
	start, end := slashWordRange(text, caret)
	if start < 0 {
		return text, caret
	}
	runes := []rune(text)
	replacement := []rune("/" + name + " ")
	return string(runes[:start]) + string(replacement) + string(runes[end:]), start + len(replacement)
}

// slashWordRange 返回光标所在词的 rune 范围；该词不以 / 开头时返回 -1。
func slashWordRange(text string, caret int) (int, int) {
	// 1. 按 rune 范围查找斜杠词，不把中文 UTF-8 字节当光标位置。
	runes := []rune(text)
	caret = max(0, min(caret, len(runes)))
	start, end := caret, caret
	for start > 0 && runes[start-1] != ' ' && runes[start-1] != '\n' && runes[start-1] != '\t' {
		start--
	}
	for end < len(runes) && runes[end] != ' ' && runes[end] != '\n' && runes[end] != '\t' {
		end++
	}
	if start == end || runes[start] != '/' {
		return -1, -1
	}
	return start, end
}

// getSkillCatalogKey 返回一组可用技能的缓存键：已有对话由对话决定，草稿由 Agent、Executor 和目录决定。
func getSkillCatalogKey(conversationID defs.ConversationID, agentName, executorID, directory string) skillCatalogKey {
	// 1. 已有对话的技能不再随草稿字段变化。
	if conversationID != "" {
		return skillCatalogKey{ConversationID: conversationID}
	}
	return skillCatalogKey{AgentName: agentName, ExecutorID: executorID, Directory: directory}
}

// splitDirectoryInput 把用户输入的目录拆成要列出的上级目录和同层的名称前缀，规则与 WebUI 一致。
func splitDirectoryInput(input string) (parent, prefix string) {
	// 1. 显式的当前位置、上层和主目录按完整目录读取，其余只取最后一个斜线前的路径。
	path := strings.TrimSpace(input)
	if path == "." || path == ".." || path == "~" {
		return path + "/", ""
	}
	separator := strings.LastIndex(path, "/")
	if separator < 0 {
		return ".", path
	}
	return path[:separator+1], path[separator+1:]
}

// getWorkLocationDisplay 将已选择的目录和机器分开，未选目录不借用执行器的默认路径。
func (d *Desktop) getWorkLocationDisplay() (label, host string, icon *ui.SVG) {
	id, dir := d.newExecutor, d.newDirectory
	if d.workspace.record.ID != "" {
		id, dir = getWorkLocation(d.workspace.record)
	}
	// 1. 只使用已加载的执行器类型；列表到达前不猜机器身份。
	for _, executor := range d.executors {
		if executor.ID != id {
			continue
		}
		if executor.Kind != "" && executor.Kind != defs.ExecutorKindLocal {
			host = cmp.Or(getSingleLine(executor.Description), executor.ID)
		}
		if executor.Kind == defs.ExecutorKindVirtual || executor.Kind == defs.ExecutorKindMemory {
			return d.t("workspace.temporary"), host, kit.IconFiles
		}
		break
	}
	// 2. 项目名称只在执行器和目录都一致时生效。
	if dir == "" {
		return d.t("workspace.chooseFolder"), host, kit.IconFolder
	}
	for _, project := range d.projects {
		if project.ExecutorID == id && project.Directory == dir && project.Name != "" {
			return project.Name, host, kit.IconFolder
		}
	}
	return filepath.Base(dir), host, kit.IconFolder
}

// getWorkLocation 返回对话的工作位置：默认 Executor（为空时是 local）和它在这个对话里的目录；没有记录目录时目录为空串。
func getWorkLocation(conv defs.Conversation) (executorID, directory string) {
	// 1. 默认 Executor 为空时按 local 取目录。
	executorID = conv.ExecutorSettings.DefaultExecutorID
	if executorID == "" {
		executorID = defs.LocalExecutorID
	}
	return executorID, conv.ExecutorSettings.WorkspaceDirectories[executorID]
}

// executorSuffix 仅在来源与会话默认 Executor 不同时返回 @executor。
func (w *desktopConversation) executorSuffix(id string) string {
	defaultID, _ := getWorkLocation(w.record)
	if id == "" || id == defaultID {
		return ""
	}
	return "@" + id
}

// getRecentDirectories 返回 executorID 最近用过的目录：默认 Executor 是它的对话的工作目录；
// conversations 按更新时间从新到旧排列，去重后最多 limit 个，没有记录目录的对话跳过。
func getRecentDirectories(conversations []defs.Conversation, executorID string, limit int) []string {
	// 1. 依次取每个对话的工作位置，只留这个 Executor 的，重复的保留最新的那次。
	directories := []string{}
	for _, conv := range conversations {
		convExecutorID, directory := getWorkLocation(conv)
		if convExecutorID != executorID || directory == "" || slices.Contains(directories, directory) {
			continue
		}
		directories = append(directories, directory)
		if len(directories) == limit {
			break
		}
	}
	return directories
}

// getDefaultDirectory 返回 Executor 在配置里的默认根目录；找不到 Executor 时为空。
func getDefaultDirectory(executors []conversation.ExecutorDetails, executorID string) string {
	// 1. 目录列表不大，直接按 ID 查找。
	index := slices.IndexFunc(executors, func(executor conversation.ExecutorDetails) bool { return executor.ID == executorID })
	if index < 0 {
		return ""
	}
	return executors[index].WorkspaceDirectory
}

// getSessionControlKey 输入和流式正文不改变模型选择结构。
func (d *Desktop) getSessionControlKey(tab *sessionTab, location string) sessionControlKey {
	tab.optionsChanged.Get()

	d.connectionChanged.Get()
	info := tab.getSessionInfo()
	key := sessionControlKey{agent: info.Session.AgentName, location: location, count: len(tab.models.Models), agents: len(d.agents), loading: tab.modelLoading, ready: tab.readingReady, switching: tab.agentSwitching, detached: info.Session.DetachedConversationID != "", connected: d.connectionState == runtimeclient.ConnectionConnected}
	// 选中值由控件自行订阅；等值的 ACP 快照不替换控件。
	if opts := tab.externalOptions; opts != nil {
		var groups []defs.ExternalOptionGroup
		add := func(g *defs.ExternalOptionGroup) {
			if g != nil {
				copy := *g
				copy.CurrentValue = ""
				groups = append(groups, copy)
			}
		}
		add(opts.Model)
		add(opts.Mode)
		add(opts.Thought)
		for i := range opts.Others {
			add(&opts.Others[i])
		}
		data, _ := json.Marshal(groups)
		key.external = string(data)
	}
	if key.count > 0 {
		key.models = tab.models.Models[0]
	}
	if tab.workspace.record.ID == "" {
		key.agent, key.executor, key.directory = d.newAgent, d.newExecutor, d.newDirectory
	}
	return key
}

// getModelCatalogRequest 按工作目录读取完整模型目录；绑定 Session 的查询只返回该 Agent 的模型。
func (tab *sessionTab) getModelCatalogRequest() runtime.ListModelsRequest {
	// 1. 外部会话使用自己的实际执行位置。
	record := tab.getSessionInfo().Session
	executor, cwd := getWorkLocation(tab.workspace.record)
	if record.External != nil {
		executor = cmp.Or(record.External.ExecutorID, executor)
		cwd = cmp.Or(record.External.Cwd, cwd)
	}
	return runtime.ListModelsRequest{AgentName: record.AgentName, ExecutorID: executor, Cwd: cwd}
}

// getNativeAgentName 从外部模型切回时优先接回零轮前任，其次使用默认原生 Agent。
func (d *Desktop) getNativeAgentName(record defs.Session) string {
	// 1. 已配置的原生 Agent 中优先使用 default。
	if h := record.AgentHandoff; h != nil && h.PreviousExternal == nil {
		return h.PreviousAgent
	}
	var name string
	for _, agent := range d.agents {
		if !agent.Type.IsExternal() && (name == "" || agent.Name == "default") {
			name = agent.Name
		}
	}
	return name
}

// getSelectableModels 返回工作目录的模型；快捷键与运行中的会话只允许选同一 Agent 的模型。
func (d *Desktop) getSelectableModels(tab *sessionTab, agent *runtime.AgentInfo, onlySessionAgent bool) []*defs.ModelDefinition {
	// 1. 当前外部模型以会话实时选项为准，其他服务沿用工作目录的完整目录。
	models := tab.models.Models
	if agent != nil && tab.externalOptions != nil && tab.externalOptions.Model != nil && len(tab.externalOptions.Model.Options) > 0 {
		models = slices.DeleteFunc(slices.Clone(models), func(m *defs.ModelDefinition) bool { return m != nil && m.Ref.ProviderID == agent.Name })
		for _, v := range tab.externalOptions.Model.Options {
			models = append(models, &defs.ModelDefinition{Ref: defs.ModelRef{ProviderID: agent.Name, ModelID: v.Value}, DisplayName: v.Label, Icon: agent.Icon})
		}
	}
	if onlySessionAgent {
		models = slices.DeleteFunc(slices.Clone(models), func(m *defs.ModelDefinition) bool {
			if m == nil {
				return false
			}
			if agent != nil {
				return m.Ref.ProviderID != agent.Name
			}
			return slices.ContainsFunc(d.agents, func(a runtime.AgentInfo) bool { return a.Type.IsExternal() && a.Name == m.Ref.ProviderID })
		})
	}
	return models
}

// getModelOptions 返回模型下拉的选项：第一项是 Agent 默认，其后按服务分组，每组前有一个分组标题；每个模型的说明是它所属的服务，搜索服务名也能命中。
func getModelOptions(models []*defs.ModelDefinition, defaultLabel string) []kit.SelectOption {
	// 1. 服务按首次出现的顺序分组。
	options := []kit.SelectOption{{Value: "", Label: defaultLabel}}
	providers := []string{}
	for _, model := range models {
		if model != nil && !slices.Contains(providers, model.Ref.ProviderID) {
			providers = append(providers, model.Ref.ProviderID)
		}
	}
	// 2. 分组标题不是选项，不参与选择。
	for _, provider := range providers {
		options = append(options, kit.SelectOption{Label: provider, Header: true})
		for _, model := range models {
			if model == nil || model.Ref.ProviderID != provider {
				continue
			}
			label := model.DisplayName
			if label == "" {
				label = model.Ref.ModelID
			}
			options = append(options, kit.SelectOption{Value: model.Ref.String(), Label: label, Description: provider})
		}
	}
	return options
}

// getSelectedModelDefinition 从会话目录取所选的模型定义，未指定时取 Agent 默认模型的定义。
func getSelectedModelDefinition(list runtime.ModelList, model string) *defs.ModelDefinition {
	// 1. 空选择就是 Agent 默认模型。
	if model == "" && list.AgentDefaultModel != (defs.ModelRef{}) {
		model = list.AgentDefaultModel.String()
	}
	for _, definition := range list.Models {
		if definition != nil && definition.Ref.String() == model {
			return definition
		}
	}
	return nil
}

// getReasoningEfforts 返回所选模型支持的推理档位。
func getReasoningEfforts(list runtime.ModelList, model string) []string {
	// 1. 从会话目录读取显式或默认模型的档位。
	if definition := getSelectedModelDefinition(list, model); definition != nil {
		return definition.ReasoningEfforts
	}
	return nil
}

// getQueueShortcut 返回排队快捷键的提示文字。
func getQueueShortcut() string {
	// 1. macOS 用 Command，其余平台用 Ctrl。
	if goruntime.GOOS == "darwin" {
		return "⌘+Enter"
	}
	return "Ctrl+Enter"
}

// getPreviousUserMessage 返回第 offset 条（从最近一条往前数，1 为最近）用户文字消息；没有更早的返回 false。
func getPreviousUserMessage(items []viewItem, offset int) (string, bool) {
	// 1. 只算有文字的用户消息，图片和上下文材料不进输入框。
	for index := len(items) - 1; index >= 0; index-- {
		if !isUserMessage(items[index].Item) {
			continue
		}
		text := contentText(items[index].Item.Message.Content)
		if text == "" {
			continue
		}
		if offset--; offset == 0 {
			return text, true
		}
	}
	return "", false
}

// getSingleLine 把多行文字折成一行，连续空白合并成一个空格。
func getSingleLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// getModelTooltip 返回模型按钮的提示：「服务 / 模型」；没选模型时是 Agent 默认的说明。
func getModelTooltip(models []*defs.ModelDefinition, model, defaultLabel string) string {
	// 1. 目录里找不到的模型（例如服务已被删除）显示原始引用。
	if model == "" {
		return defaultLabel
	}
	for _, definition := range models {
		if definition != nil && definition.Ref.String() == model {
			name := definition.DisplayName
			if name == "" {
				name = definition.Ref.ModelID
			}
			return definition.Ref.ProviderID + " / " + name
		}
	}
	return model
}

// getDirectoryErrorDetail 返回目录解析失败的原因：去掉 RPC 方法名和错误类别前缀，只留「不是目录：路径」这类原文。
func getDirectoryErrorDetail(err error) string {
	// 1. serve 把校验原因放在 "invalid executor settings: " 之后。
	_, detail, found := strings.Cut(err.Error(), "invalid executor settings: ")
	if !found {
		return err.Error()
	}
	return detail
}

// getSessionCrumbs 返回从主 Agent 到 readingSessionID 的面包屑：沿父 Session 链向上，根 Session 名为 rootName，
// 子 Session 依次用任务名、Agent 名、Session ID；父链断开时从能找到的最上一级开始。readingSessionID 未知时返回 nil。
func getSessionCrumbs(infos []runtime.SessionRuntimeInfo, rootSessionID, readingSessionID defs.SessionID, rootName string) []sessionCrumb {
	// 1. 从当前 Session 逐级取父 Session，用 seen 防止父链成环。
	byID := make(map[defs.SessionID]defs.Session, len(infos))
	for _, info := range infos {
		byID[info.Session.ID] = info.Session
	}
	crumbs := []sessionCrumb{}
	seen := map[defs.SessionID]bool{}
	for id := readingSessionID; id != "" && !seen[id]; {
		seen[id] = true
		info, found := byID[id]
		if !found {
			break
		}
		name := rootName
		if id != rootSessionID {
			name = cmp.Or(info.TaskName, info.AgentName, string(id))
		}
		crumbs = append(crumbs, sessionCrumb{SessionID: id, Name: name})
		id = info.ParentSessionID
	}
	// 2. 链是从当前向根收集的，反转成「主 Agent › … › 当前」。
	slices.Reverse(crumbs)
	return crumbs
}

// getUniqueTitles 返回与 titles 等长的标题：第 n 个重复的标题追加「 (n)」，第一个保持原样。
func getUniqueTitles(titles []string) []string {
	// 1. 按出现顺序取第一个未被占用的名字，已经带后缀的标题也占位，结果互不相同。
	used := make(map[string]bool, len(titles))
	unique := make([]string, len(titles))
	for index, title := range titles {
		candidate := title
		for number := 2; used[candidate]; number++ {
			candidate = fmt.Sprintf("%s (%d)", title, number)
		}
		used[candidate] = true
		unique[index] = candidate
	}
	return unique
}

// getTurnInputIndex 返回 Turn 开始时用户输入在 items 里的下标，找不到时返回 -1。
// 输入取 Turn 已保存范围内第一条用户消息，范围内没有（排队插入在 Turn 之前）时取它之前最近的一条。
func getTurnInputIndex(turn defs.Turn, items []viewItem) int {
	// 1. 没有保存 Item 的 Turn（刚创建）没有可对应的消息。
	first, last := uint64(turn.ItemsRange.FirstOrdinal), uint64(turn.ItemsRange.LastOrdinal)
	if first == 0 {
		return -1
	}
	// 2. 范围内的优先，其次是之前最近的一条。
	inRange, before := -1, -1
	for index, view := range items {
		if !isUserMessage(view.Item) || view.Ordinal == 0 {
			continue
		}
		switch ordinal := uint64(view.Ordinal); {
		case ordinal < first:
			before = index
		case last == 0 || ordinal <= last:
			if inRange < 0 {
				inRange = index
			}
		}
	}
	if inRange >= 0 {
		return inRange
	}
	return before
}

// getTurnInputSummary 返回 Turn 开始时用户输入的单行摘要，最多 maxRunes 个字符；找不到输入时返回空串。
func getTurnInputSummary(turn defs.Turn, items []viewItem, maxRunes int) string {
	index := getTurnInputIndex(turn, items)
	if index < 0 {
		return ""
	}
	summary := getSingleLine(contentText(items[index].Item.Message.Content))
	if runes := []rune(summary); len(runes) > maxRunes {
		summary = string(runes[:maxRunes]) + "…"
	}
	return summary
}

// getProtocolLabel 返回模型协议的可读名称；未知协议原样返回。
func getProtocolLabel(protocol string) string {
	switch protocol {
	case "openai_chat":
		return "OpenAI Chat"
	case "openai_responses":
		return "OpenAI Responses"
	case "claude":
		return "Claude"
	}
	return protocol
}

// isNoModelError 错误是不是 serve 返回的「还没有配置任何模型」？
func isNoModelError(err error) bool {
	return strings.Contains(err.Error(), "no model is configured")
}

// joinConversationIDs 把对话 ID 用逗号连接成可直接显示的文字。
func joinConversationIDs(ids []defs.ConversationID) string {
	texts := make([]string, len(ids))
	for i, id := range ids {
		texts[i] = string(id)
	}
	return strings.Join(texts, ", ")
}

// shortcutHint 按平台显示快捷键的修饰键和键名。
func shortcutHint(mods ui.Modifiers, key string) string {
	// 1. macOS 使用系统符号，其他平台用加号分隔。
	var prefix string
	if goruntime.GOOS == "darwin" {
		if mods&ui.Ctrl != 0 {
			prefix += "⌃"
		}
		if mods&ui.Alt != 0 {
			prefix += "⌥"
		}
		if mods&ui.Shift != 0 {
			prefix += "⇧"
		}
		if mods&ui.Super != 0 {
			prefix += "⌘"
		}
	} else {
		if mods&ui.Ctrl != 0 {
			prefix += "Ctrl+"
		}
		if mods&ui.Alt != 0 {
			prefix += "Alt+"
		}
		if mods&ui.Shift != 0 {
			prefix += "Shift+"
		}
	}
	return prefix + key
}

func newKeyValueRows(values map[string]string) []*keyValueDraft {
	var rows []*keyValueDraft
	for _, name := range slices.Sorted(maps.Keys(values)) {
		rows = append(rows, &keyValueDraft{Name: name, Value: values[name]})
	}
	return rows
}

// keyValueMap 忽略空名称，保留值的原文。没有可保存的行时省略配置项。
func keyValueMap(rows []*keyValueDraft) map[string]string {
	var values map[string]string
	for _, row := range rows {
		if name := strings.TrimSpace(row.Name); name != "" {
			if values == nil {
				values = map[string]string{}
			}
			values[name] = row.Value
		}
	}
	return values
}

const (
	// userMessagePreviewLines 是用户卡片与 Agent 来信默认折叠时保留的可见行数。
	userMessagePreviewLines = 4
	// userMessagePreviewHardMaxLines 与 userMessagePreviewMaxRunes 限定折叠态送入排版引擎的最大预览预算。
	userMessagePreviewHardMaxLines = 8
	userMessagePreviewMaxRunes     = 1200
	// userMessageDirectMaxBytes 与 userMessageDirectMaxLines 超过后展开态切到分段虚拟列表，避免单段超大排版击穿缓存。
	userMessageDirectMaxBytes    = 8 << 10
	userMessageDirectMaxLines    = 80
	userMessageChunkMaxRunes     = 512
	userMessageMaxExpandedHeight = 480
)

// getMessagePreviewText 按硬换行和字符上限截取折叠态预览文本，并返回原文是否被截断。
func getMessagePreviewText(text string, maxLines, maxRunes int) (string, bool) {
	// 1. 按 UTF-8 字符顺序扫描，达到行数或字符预算立即截断，不遍历整篇超长正文。
	lines := 1
	runes := 0
	for index, r := range text {
		if r == '\n' {
			lines++
			if lines > maxLines {
				return text[:index], true
			}
		}
		runes++
		if runes > maxRunes {
			return text[:index], true
		}
	}
	return text, false
}

// isLargeUserMessage 用户消息展开后是否应走分段虚拟列表？
func isLargeUserMessage(text string) bool {
	return len(text) > userMessageDirectMaxBytes || strings.Count(text, "\n") > userMessageDirectMaxLines
}

// splitUserMessageChunks 把超长文本按换行和单段字符上限切分成虚拟列表行；保留空行，超长无换行行尽量在空白处断开。
func splitUserMessageChunks(text string, maxRunes int) []string {
	// 1. 按硬换行拆分，短行直接保留，超长单行再按字符预算切片。
	rawLines := strings.Split(text, "\n")
	chunks := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if len(line) <= maxRunes {
			chunks = append(chunks, line)
			continue
		}
		rest := line
		for len(rest) > 0 {
			if len(rest) <= maxRunes {
				chunks = append(chunks, rest)
				break
			}
			// 2. 扫描最多 maxRunes 个字符，并在末尾 64 个字符内记住最后一个空白位置以便整词断开。
			cut := len(rest)
			lastSpace := -1
			count := 0
			for index, r := range rest {
				if count == maxRunes {
					cut = index
					break
				}
				if (r == ' ' || r == '\t') && count >= maxRunes-64 {
					lastSpace = index + utf8.RuneLen(r)
				}
				count++
			}
			if cut == len(rest) {
				chunks = append(chunks, rest)
				break
			}
			if lastSpace > 0 {
				cut = lastSpace
			}
			chunks = append(chunks, rest[:cut])
			rest = rest[cut:]
		}
	}
	return chunks
}

const (
	// localServerID 表示默认本机 Runtime Server。
	localServerID = "local"
	// runtimeServerWSPath 是 Runtime Server 默认的 WebSocket 路径。
	runtimeServerWSPath = "/api/v1/openvaala"
)

type remoteServerInput struct {
	URL, Token, DefaultName string
	ExtractedToken          bool
	WorldTarget             *world.RemoteAccessTarget
}

// parseRemoteServerInput 把用户粘贴的 openvaala web 链接、ws(s) 链接或 host:port 规范成干净的 WebSocket 地址和令牌。
// 当输入串自带 token 时 extractedToken 为 true，调用方可据此自动覆盖表单里的令牌框。
func parseRemoteServerInput(rawURL, fallbackToken string) (remoteServerInput, error) {
	// 1. 去掉空白；无 scheme 时默认按 ws:// 解析。
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return remoteServerInput{}, errors.New("server address is required")
	}
	if page, _, ok := strings.Cut(trimmed, "#world="); ok {
		target, err := world.ParseRemoteAccessURL(trimmed)
		if err != nil {
			return remoteServerInput{}, err
		}
		// 2. World 档案只保留页面来源和公开目标；无效页面从拨号入口选取。
		if !strings.Contains(page, "://") {
			page = "https://" + strings.TrimPrefix(page, "//")
		}
		var origin string
		if u, err := url.Parse(page); err == nil && u.Hostname() != "" {
			switch u.Scheme {
			case "http", "https", "ws", "wss":
				origin = (&url.URL{Scheme: strings.Replace(u.Scheme, "ws", "http", 1), Host: u.Host}).String()
			}
		}
		token := target.Token
		target.Token = ""
		link, err := world.FormatRemoteAccessURL(origin, target)
		if err != nil {
			return remoteServerInput{}, err
		}
		return remoteServerInput{URL: link, Token: cmp.Or(token, strings.TrimSpace(fallbackToken)), ExtractedToken: token != "", DefaultName: target.Name, WorldTarget: &target}, nil
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "ws://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil {
		return remoteServerInput{}, fmt.Errorf("invalid server address: %w", err)
	}
	// 3. 按协议规范 scheme 和路径，并从 fragment 或 query 里拆出 token。
	token := ""
	if parsed.Fragment != "" {
		if fragQuery, fragErr := url.ParseQuery(parsed.Fragment); fragErr == nil {
			token = strings.TrimSpace(fragQuery.Get("token"))
		}
	}
	if token == "" {
		token = strings.TrimSpace(parsed.Query().Get("token"))
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http":
		parsed.Scheme = "ws"
		parsed.Path, parsed.RawPath = runtimeServerWSPath, ""
	case "https":
		parsed.Scheme = "wss"
		parsed.Path, parsed.RawPath = runtimeServerWSPath, ""
	case "ws", "wss":
		parsed.Scheme = strings.ToLower(parsed.Scheme)
		if parsed.Path == "" || parsed.Path == "/" {
			parsed.Path, parsed.RawPath = runtimeServerWSPath, ""
		}
	default:
		return remoteServerInput{}, fmt.Errorf("unsupported server url scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return remoteServerInput{}, errors.New("server host is required")
	}
	// 4. 清除查询参数和 fragment，只保存干净连接地址。
	parsed.RawQuery, parsed.Fragment, parsed.RawFragment = "", "", ""
	if token != "" {
		return remoteServerInput{URL: parsed.String(), Token: token, DefaultName: parsed.Hostname(), ExtractedToken: true}, nil
	}
	return remoteServerInput{URL: parsed.String(), Token: strings.TrimSpace(fallbackToken), DefaultName: parsed.Hostname()}, nil
}

// getServerDisplay 返回列表标题和次行地址；相同文字只显示一次。
func getServerDisplay(server remoteServer) (name, address string) {
	input, _ := parseRemoteServerInput(server.URL, "")
	raw := server.URL
	name = server.Name
	if target := input.WorldTarget; target != nil {
		name = cmp.Or(name, target.Name)
		if target.Node != "" && target.Domain != "" {
			address = (world.Address{Node: target.Node, Domain: target.Domain}).NodeAddress()
		}
		if len(target.Entries.DirectURLs) > 0 {
			raw = target.Entries.DirectURLs[0]
		} else {
			raw = target.Entries.Relays[0]
		}
	}
	if server.NodeAddr != nil {
		address = *server.NodeAddr
	}
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Hostname() == "" {
		return cmp.Or(name, server.ID), address
	}
	name, address = cmp.Or(name, endpoint.Hostname()), cmp.Or(address, endpoint.Host)
	if name == address {
		address = ""
	}
	return name, address
}

// newRemoteServerID 生成不与现有档案冲突的远端服务器稳定 ID。
func newRemoteServerID(existing []remoteServer) string {
	for index := 1; ; index++ {
		candidate := fmt.Sprintf("remote-%d", index)
		if !slices.ContainsFunc(existing, func(s remoteServer) bool { return s.ID == candidate }) {
			return candidate
		}
	}
}

// getSidebarProjectKey 编码服务器和工作位置；未归属不区分 Executor。
func getSidebarProjectKey(serverID string, location defs.WorkLocation) string {
	// 1. 编码独立路径分量。
	if location.Directory == "" {
		location.ExecutorID = ""
	}
	key, _ := json.Marshal([3]string{serverID, location.ExecutorID, location.Directory})
	return string(key)
}

// sortSidebarProjects 复制并排序可见项目，未归属始终排在最后。
func sortSidebarProjects(projects []sidebarProject, manualOrder []string) []sidebarProject {
	// 1. 按手动位置比较已排过的项目，其余按活跃度比较。
	ranks := make(map[string]int, len(manualOrder))
	for i, key := range manualOrder {
		ranks[key] = i + 1
	}
	result := slices.Clone(projects)
	slices.SortStableFunc(result, func(a, b sidebarProject) int {
		if a.project.Directory == "" && b.project.Directory == "" {
			return 0
		}
		if a.project.Directory == "" {
			return 1
		}
		if b.project.Directory == "" {
			return -1
		}
		if n := cmp.Compare(ranks[a.key()], ranks[b.key()]); n != 0 {
			return n
		}
		return cmp.Compare(cmp.Or(b.project.LatestUpdatedAt, b.project.CreatedAt), cmp.Or(a.project.LatestUpdatedAt, a.project.CreatedAt))
	})
	return result
}

// mergeVisibleProjectOrder 重新填入可见位置，并保留隐藏和离线项目的位置。
func mergeVisibleProjectOrder(savedOrder, reorderedVisible []string) []string {
	// 1. 同一个项目只占一个位置，重复键保留首次出现的位置。
	savedOrder = uniqueProjectOrder(savedOrder)
	reorderedVisible = uniqueProjectOrder(reorderedVisible)
	saved := make(map[string]bool, len(savedOrder))
	for _, key := range savedOrder {
		saved[key] = true
	}
	visible := make(map[string]bool, len(reorderedVisible))
	slots := make([]string, 0, len(savedOrder)+len(reorderedVisible))
	for _, key := range reorderedVisible {
		visible[key] = true
		if !saved[key] {
			slots = append(slots, key)
		}
	}
	slots = append(slots, savedOrder...)
	// 2. 按重排结果依次填回可见位置。
	index := 0
	for i, key := range slots {
		if visible[key] {
			slots[i] = reorderedVisible[index]
			index++
		}
	}
	return slots
}

// uniqueProjectOrder 按首次出现的顺序保留项目键。
func uniqueProjectOrder(order []string) []string {
	seen := make(map[string]bool, len(order))
	keys := make([]string, 0, len(order))
	for _, key := range order {
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys
}

// location 返回项目所在位置；未归属用空位置查询。
func (p sidebarProject) location() defs.WorkLocation {
	if p.project.Directory == "" {
		return defs.WorkLocation{}
	}
	return defs.WorkLocation{ExecutorID: p.project.ExecutorID, Directory: p.project.Directory}
}

// key 返回持久化项目键，同一 Runtime 的档案共用该键。
func (p sidebarProject) key() string { return getSidebarProjectKey(p.server.serverID, p.location()) }

// getSidebarWorkLocation 返回对话用于项目匹配的位置。
func getSidebarWorkLocation(conv defs.Conversation) defs.WorkLocation {
	location := conv.ExecutorSettings.GetConversationWorkLocation()
	if location.Directory == "" {
		return defs.WorkLocation{}
	}
	return location
}

// isSidebarConversationVisible 对话是否未归档且属于当前来源？
func isSidebarConversationVisible(conv defs.Conversation, source string) bool {
	return conv.ArchivedAt == 0 && (source == "" || source == "all" || source == string(cmp.Or(conv.Source, defs.ConversationSourceLocal)))
}

// getSidebarProjectParent 返回项目父目录，保留根目录和远端原有的分隔符。
func getSidebarProjectParent(directory string) string {
	// 1. 去掉尾部分隔符并分出最后一级。
	path := strings.TrimRight(directory, `/\`)
	separator := strings.LastIndexAny(path, `/\`)
	if separator < 0 {
		return ""
	}
	if separator == 0 || (separator == 2 && path[1] == ':') {
		return path[:separator+1]
	}
	return path[:separator]
}

// truncateSidebarWorkPath 保留能放下的最长路径后缀；最后一级也放不下时从右侧省略。
func truncateSidebarWorkPath(path string, fits func(string) bool) string {
	// 1. 先测完整路径，再逐段去掉前缀。
	if fits(path) {
		return path
	}
	trimmed := strings.TrimRight(path, `/\`)
	lastSegment := cmp.Or(trimmed, path)
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != '/' && trimmed[i] != '\\' {
			continue
		}
		lastSegment = trimmed[i+1:]
		if suffix := "…" + trimmed[i:]; fits(suffix) {
			return suffix
		}
	}
	if fits(lastSegment) {
		return lastSegment
	}
	if !fits("…") {
		return ""
	}
	// 2. 最后一段按字符找能放入的前缀。
	characters := []rune(lastSegment)
	n := sort.Search(len(characters), func(i int) bool { return !fits(string(characters[:i+1]) + "…") })
	return string(characters[:n]) + "…"
}

// getProjectOperationError 将项目写入错误转成对话框的提示。
func (d *Desktop) getProjectOperationError(err error) error {
	// 1. 仅匹配项目接口的约定错误，其余保留服务端原文。
	var rpcErr *runtimeclient.ResponseError
	if errors.As(err, &rpcErr) {
		switch {
		case rpcErr.Code == runtimeprotocol.ErrorCodeInvalidParams && rpcErr.Message == "project name is required":
			return errors.New(d.t("sidebar.project.nameRequired"))
		case rpcErr.Code == runtimeprotocol.ErrorCodeRuntime && rpcErr.Message == "project still has conversations":
			return errors.New(d.t("sidebar.project.deleteBlocked"))
		}
	}
	return fmt.Errorf(d.t("sidebar.project.operationFailed"), err)
}
