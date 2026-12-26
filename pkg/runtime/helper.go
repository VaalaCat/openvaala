package runtime

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// isRelativeWorkspacePath 路径是否为不会越过起始目录的相对路径？
func isRelativeWorkspacePath(ws workspace.Workspace, target string) bool {
	// 1. 本机按宿主系统判断；POSIX 路径清理后不允许以 .. 离开基准目录。
	if ws.GetPathStyle() == defs.PathStyleWindows {
		return workspace.IsLocalWindowsPath(target)
	}
	cleaned := path.Clean(target)
	return !path.IsAbs(cleaned) && cleaned != ".." && !strings.HasPrefix(cleaned, "../")
}

// pathForGit 将工作区路径换成 Git 使用的斜杠路径。
func pathForGit(ws workspace.Workspace, target string) string {
	// 1. POSIX 工作区只清理路径，保留文件名里的反斜杠。
	style := ws.GetPathStyle()
	target = workspace.CleanPath(style, target)
	if style == defs.PathStyleWindows {
		return strings.ReplaceAll(target, `\`, "/")
	}
	return target
}

// getTitleFromInput 从用户原始正文生成对话标题。
func getTitleFromInput(content []*defs.Content) string {
	// 1. 跳过附带的上下文材料，取第一行非空正文，合并连续空白后截取前 40 个 Unicode 字符。
	for _, block := range content {
		if block.Kind != defs.ContentText || block.Text.IsContext {
			continue
		}
		for _, line := range strings.Split(block.Text.Text, "\n") {
			if words := strings.Fields(line); len(words) > 0 {
				runes := []rune(strings.Join(words, " "))
				return string(runes[:min(len(runes), 40)])
			}
		}
	}
	return ""
}

// newRuntimeDefinitions 整理对话使用的定义和模型索引。
func newRuntimeDefinitions(source *Definitions) *runtimeDefinitions {
	// 1. 没有 ExecutorProvider 时换成空列表。
	executors := source.Executors
	if executors == nil {
		executors = executor.NewConfigExecutorProvider(nil)
	}
	// 2. 复制各类定义，并创建空的模型索引。
	definitions := &runtimeDefinitions{
		defaultAgentName: source.defaultAgentName,
		conversationDefinitions: &conversation.ConversationDefinitions{
			Agents:             slices.Clone(source.Agents),
			Models:             slices.Clone(source.Models),
			MCPServers:         slices.Clone(source.MCPServers),
			Hooks:              slices.Clone(source.Hooks),
			Executors:          executors,
			ExtraTools:         source.ExtraTools,
			Skills:             slices.Clone(source.Skills),
			DisabledSkillNames: slices.Clone(source.DisabledSkillNames),
		},
		modelsByRef:        make(map[defs.ModelRef]*defs.ModelDefinition, len(source.Models)),
		agentDefaultModels: make(map[string]defs.ModelRef, len(source.Agents)),
	}
	// 3. 按模型引用和 Agent 名称登记模型。
	for _, model := range source.Models {
		definitions.modelsByRef[model.Ref] = model
	}
	for _, definition := range source.Agents {
		definitions.agentDefaultModels[definition.Name] = definition.Model
	}
	return definitions
}

// isSameExecutorSettings 两份 Executor 设置是否相同？
func isSameExecutorSettings(a, b defs.ExecutorSettings) bool {
	// 1. 比较默认 Executor、可用列表和工作目录；nil 与空列表、空目录表算相同。
	return a.DefaultExecutorID == b.DefaultExecutorID && slices.Equal(a.ExecutorIDs, b.ExecutorIDs) &&
		maps.Equal(a.WorkspaceDirectories, b.WorkspaceDirectories)
}

// IsSameSessionRuntimeInfo 两份 Session 运行信息是否相同？
func IsSameSessionRuntimeInfo(a, b SessionRuntimeInfo) bool {
	// 1. 比较 Session 记录、运行状态、轮次、模型及用量。
	return defs.IsSameSession(a.Session, b.Session) && a.State == b.State && a.ActiveTurnID == b.ActiveTurnID &&
		a.LastTurnID == b.LastTurnID && a.LastTurnStatus == b.LastTurnStatus && a.ActiveTurnModel == b.ActiveTurnModel &&
		a.Context == b.Context && a.Usage == b.Usage
}

// newSkillInfos 取出各 skill 的展示字段。
func newSkillInfos(skills []*skill.Skill) []skill.SkillInfo {
	// 1. 按原顺序提取名称、说明、路径、Executor 和禁用状态。
	infos := make([]skill.SkillInfo, 0, len(skills))
	for _, item := range skills {
		infos = append(infos, skill.SkillInfo{
			Name:        item.Name,
			Description: item.Description,
			Path:        item.Path,
			Executor:    item.Executor,
			Disabled:    item.Disabled,
		})
	}
	return infos
}

// newAgentInfos 按定义的顺序取出各 Agent 的名称、类型、说明和默认模型。
func newAgentInfos(agents []*agent.AgentDefinition) []AgentInfo {
	// 1. 默认模型未指定时保持零值，序列化时省略。
	infos := make([]AgentInfo, len(agents))
	for index, definition := range agents {
		infos[index] = AgentInfo{
			Name: definition.Name, Type: cmp.Or(definition.Type, defs.AgentTypeNative),
			Description: definition.Description, DefaultModel: definition.Model,
			Icon: definition.GetIconKey(),
		}
	}
	return infos
}

// newExecutorDetails 按列表顺序取出各 Executor 的种类、说明、默认根目录和能否打开桌面。
func newExecutorDetails(executors []executor.Executor) []conversation.ExecutorDetails {
	// 1. 按列表顺序提取 Executor 的展示字段，检查能否打开桌面。
	details := make([]conversation.ExecutorDetails, len(executors))
	for index, listed := range executors {
		definition := listed.GetDefinition()
		status, _ := executor.GetEnvdExecutorStatus(listed)
		details[index] = conversation.ExecutorDetails{
			ID:                 definition.ID,
			Kind:               definition.Kind,
			Description:        definition.Description,
			WorkspaceDirectory: definition.WorkspaceDirectory,
			PathStyle:          definition.GetPathStyle(),
			Status:             status,
			Capabilities:       append([]defs.ExecutorCapability{}, definition.Capabilities...),
		}
	}
	return details
}

// getEventSessionID 返回对话事件所属的 SessionID。
func getEventSessionID(event conversation.ConversationEvent) defs.SessionID {
	// 1. 从 Session 启动、更新或停止事件中取出 SessionID。
	switch event := event.(type) {
	case *conversation.ConversationSessionStarted:
		return event.Session.ID
	case *conversation.ConversationSessionEvent:
		return event.SessionID
	case *conversation.ConversationSessionStopped:
		return event.SessionID
	}
	panic(fmt.Sprintf("unsupported Conversation event %T", event))
}

// newConversationStoppedError 包装对话退出原因。
func newConversationStoppedError(conversationID defs.ConversationID, reason error) error {
	// 1. Conversation.Run 返回 nil 时只说明已退出，有退出原因时一并包装。
	if reason == nil {
		return fmt.Errorf("Conversation %s has stopped", conversationID)
	}
	return fmt.Errorf("Conversation %s has stopped: %w", conversationID, reason)
}

// countConversationMessages 统计根 Session 已保存 Item 中的对话消息数。
func countConversationMessages(items []dao.LoggedItem) int {
	// 1. 按 defs.IsConversationMessage 累加用户消息和主 Agent 回复的条数。
	count := 0
	for _, logged := range items {
		if defs.IsConversationMessage(logged.Item) {
			count++
		}
	}
	return count
}

// getArchivedConversation 返回归档状态更新后的记录，以及记录是否变化。
func getArchivedConversation(record defs.Conversation, archived bool) (archivedRecord defs.Conversation, isChanged bool) {
	// 1. 状态相同时返回原记录和 false。
	if (record.ArchivedAt != 0) == archived {
		return record, false
	}
	// 2. 归档写当前 Unix 毫秒，取消归档写 0。
	record.ArchivedAt = 0
	if archived {
		record.ArchivedAt = time.Now().UnixMilli()
	}
	return record, true
}

// resolveCreateModel 把外部模型引用解析为根 Agent 和后端初始选项。
func resolveCreateModel(request CreateConversationRequest, agents []*agent.AgentDefinition) CreateConversationRequest {
	// 1. 先应用外部模型，再应用可能随模型而变化的选项。
	for _, definition := range agents {
		if !definition.Type.IsExternal() || definition.Name != request.Model.Ref.ProviderID {
			continue
		}
		request.AgentName = definition.Name
		request.InitialOptions = slices.DeleteFunc(slices.Clone(request.InitialOptions), func(option defs.ExternalOptionSelection) bool {
			return option.Kind == "model"
		})
		model := request.Model.Ref.ModelID
		if model != "" && model != "default" {
			request.InitialOptions = slices.Insert(request.InitialOptions, 0, defs.ExternalOptionSelection{Kind: "model", Value: model})
		}
		request.Model = defs.ModelSelection{}
		break
	}
	return request
}
