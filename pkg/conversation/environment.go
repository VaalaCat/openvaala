package conversation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/executor/tools"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/externalagent/acp"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/prompt"
	"github.com/VaalaCat/openvaala/pkg/sessiontoken"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// newConversationConfig 装配一套对话配置。
func newConversationConfig(ctx context.Context, conversationID defs.ConversationID, settings, storedSettings defs.ExecutorSettings, opt *ConversationOpt,
	definitions *ConversationDefinitions, rootSessionID defs.SessionID, sessionRecords []defs.Session) (*conversationConfig, error) {
	// 1. 保存设置和定义，装配配置；失败时关闭已经建好的工作区。
	config := &conversationConfig{
		hooks:       hook.NewHooks(hook.NewHooksOpt(definitions.Hooks)),
		settings:    settings,
		definitions: definitions,
	}
	if err := assembleConversationConfig(ctx, conversationID, config, storedSettings, opt, rootSessionID, sessionRecords); err != nil {
		closeWorkspaces(ctx, config.workspaces)
		return nil, err
	}
	return config, nil
}

// BorrowExecutorWorkspace 经对话循环登记命令或串流，返回工作区和随对话停止的上下文。
func (c *conversationImpl) BorrowExecutorWorkspace(ctx context.Context, executorID string, isStream bool) (workspace.Workspace, context.Context, func(), error) {
	// 1. 提交借用请求并接收结果。
	request := executorWorkspaceBorrowRequested{executorID: executorID, isStream: isStream, reply: make(chan executorWorkspaceBorrowReply, 1)}
	select {
	case c.workspaceBorrows <- request:
	case <-c.stopped:
		return nil, nil, nil, context.Cause(c.runCtx)
	case <-ctx.Done():
		return nil, nil, nil, ctx.Err()
	}
	reply := <-request.reply
	if reply.err != nil {
		return nil, nil, nil, reply.err
	}
	// 2. 对话停止时取消命令，命令返回后注销登记。
	commandCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.runCtx, cancel)
	return reply.work, commandCtx, func() {
		stop()
		cancel()
		if isStream {
			c.executorStreams.Add(-1)
		} else {
			c.executorCommands.Add(-1)
		}
		c.tasks.Done()
	}, nil
}

// handleExecutorWorkspaceBorrow 在当前配置中查找工作区并按用途登记借用。
func (c *conversationImpl) handleExecutorWorkspaceBorrow(request executorWorkspaceBorrowRequested) {
	// 1. 查找工作区，将命令和串流分别计数。
	work, err := c.config.Load().getExecutorWorkspace(request.executorID)
	if err == nil {
		c.tasks.Add(1)
		if request.isStream {
			c.executorStreams.Add(1)
		} else {
			c.executorCommands.Add(1)
		}
	}
	request.reply <- executorWorkspaceBorrowReply{work: work, err: err}
}

// IsExecutorCommandRunning 对话是否有尚未结束的 Executor 命令或串流？
func (c *conversationImpl) IsExecutorCommandRunning() bool {
	// 1. 检查两类工作区借用。
	return c.executorCommands.Load() > 0 || c.executorStreams.Load() > 0
}

// GetExecutorDetails 返回对话中已装配的执行环境和默认项。
func (c *conversationImpl) GetExecutorDetails() ([]ExecutorDetails, string) {
	environments, defaultID := c.environmentsManager.GetEnvironments()
	return newExecutorDetails(environments, c.config.Load().executors), defaultID
}

// GetExecutor 按借用工作区时的规则校验 Executor，再从同一份配置返回 Executor。
func (c *conversationImpl) GetExecutor(executorID string) (executor.Executor, error) {
	config := c.config.Load()
	if _, err := config.getExecutorWorkspace(executorID); err != nil {
		return nil, err
	}
	index := slices.IndexFunc(config.executors, func(listed executor.Executor) bool { return listed.GetDefinition().ID == executorID })
	return config.executors[index], nil
}

// getExecutorWorkspace 返回对话中可用 Executor 已装配的工作区。
func (config *conversationConfig) getExecutorWorkspace(executorID string) (workspace.Workspace, error) {
	// 1. 在同一套对话配置中检查可用名单并查找工作区。
	if config.settings.IsExecutorAvailable(executorID) {
		for _, environment := range config.environments {
			if environment.GetID() == executorID {
				return environment.GetWorkspace(), nil
			}
		}
	}
	return nil, fmt.Errorf("unavailable executor %q", executorID)
}

// assembleConversationConfig 装配执行环境、Skill 和附加工具，校验对话配置与已有 Session 的 Agent。
func assembleConversationConfig(ctx context.Context, conversationID defs.ConversationID, config *conversationConfig, storedSettings defs.ExecutorSettings,
	opt *ConversationOpt, rootSessionID defs.SessionID, sessionRecords []defs.Session) error {
	// 1. 校验定义；需要 Executor 的对话继续装配执行环境和 Skill。
	if err := validateConversationDefinitions(config.definitions); err != nil {
		return err
	}
	if !opt.WithoutExecutors {
		if err := assembleExecutors(ctx, conversationID, config, storedSettings, opt); err != nil {
			return err
		}
	}
	// 2. 按对话加载一次附加工具，连同已有工具、Agent 和模型一起校验。
	var extraTools []executor.Tool
	if provider := config.definitions.ExtraTools; provider != nil {
		tools, err := provider.GetTools(ctx, conversationID)
		if err != nil {
			return fmt.Errorf("get extra tools: %w", err)
		}
		for _, tool := range tools {
			value := reflect.ValueOf(tool)
			switch value.Kind() {
			case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
				if value.IsNil() {
					return errors.New("extra tool is missing")
				}
			}
		}
		extraTools = slices.Clone(tools)
	}
	agentDefinitions, models, err := validateConversationConfig(ctx, config.definitions, config.skills, config.environments, extraTools...)
	if err != nil {
		return err
	}
	// 3. 校验已保存 Session 的 Agent 和根 Session 的原生模型，保存配置。
	for _, sessionRecord := range sessionRecords {
		definition, found := agentDefinitions[sessionRecord.AgentName]
		if !found {
			return newAgentNotConfiguredError(sessionRecord)
		}
		if sessionRecord.ID == rootSessionID {
			if err := validateSessionAgentType(sessionRecord, definition); err != nil {
				return err
			}
			if _, err := getAgentDefaultModel(models, definition); err != nil {
				return err
			}
		}
	}
	config.agentDefinitions, config.models = agentDefinitions, models
	config.extraTools = extraTools
	return nil
}

// assembleExecutors 向 ExecutorProvider 要本对话的 Executor，按设置打开工作区、创建执行环境并读取 Skill。
func assembleExecutors(ctx context.Context, conversationID defs.ConversationID, config *conversationConfig, storedSettings defs.ExecutorSettings, opt *ConversationOpt) error {
	// 1. 向 ExecutorProvider 要本对话的列表，memory 的 ID 和种类对不上时返回 ErrInvalidExecutorSettings，补全 local 目录，校验 Executor 设置。
	executors, err := config.definitions.Executors.GetExecutors(ctx, conversationID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(executors, func(listed executor.Executor) bool {
		definition := listed.GetDefinition()
		return (definition.ID == defs.MemoryExecutorID) != (definition.Kind == defs.ExecutorKindMemory)
	}) {
		return fmt.Errorf("%w: memory executor requires id %q and kind %q", ErrInvalidExecutorSettings, defs.MemoryExecutorID, defs.ExecutorKindMemory)
	}
	config.executors = executors
	config.settings = getFilledExecutorSettings(config.settings, executors)
	if err := validateExecutorSettings(ctx, config.settings, storedSettings, executors); err != nil {
		return err
	}
	// 2. 按可用 Executor 的顺序打开工作区并创建执行环境，默认 Executor 排在最前；每个工作区另记一份；memory 要用到默认 Executor，留到第 3 步。
	nativeAgents := slices.DeleteFunc(slices.Clone(config.definitions.Agents), func(d *agent.AgentDefinition) bool { return d.Type.IsExternal() })
	usedServers := getUsedMCPServers(nativeAgents, config.definitions.MCPServers)
	for _, availableExecutor := range getAvailableExecutors(config.settings, executors) {
		definition := availableExecutor.GetDefinition()
		if definition.Kind == defs.ExecutorKindMemory {
			continue
		}
		executorWorkspace, err := availableExecutor.NewWorkspace(ctx, &executor.NewWorkspaceRequest{
			RootDirectory:      cmp.Or(config.settings.WorkspaceDirectories[definition.ID], definition.WorkspaceDirectory),
			Environment:        opt.Environment,
			BrowserSessionName: conversationID.GetBrowserSessionName(),
		})
		if err != nil {
			return fmt.Errorf("executor %q: %w", definition.ID, err)
		}
		config.workspaces = append(config.workspaces, executorWorkspace)
		environment, err := newExecutionEnvironment(definition, executorWorkspace, opt.MaxImageBytes, usedServers)
		if err != nil {
			return fmt.Errorf("executor %q: %w", definition.ID, err)
		}
		config.environments = append(config.environments, environment)
	}
	// 3. memory 在这个对话里可用时，用默认环境算出项目名，打开 memory 工作区并建执行环境，排在最后，不影响默认 Executor。
	memoryIndex := slices.IndexFunc(executors, func(listed executor.Executor) bool { return listed.GetDefinition().Kind == defs.ExecutorKindMemory })
	if memoryIndex >= 0 && len(config.environments) > 0 && config.settings.IsExecutorAvailable(defs.MemoryExecutorID) {
		defaultEnvironment := config.environments[0]
		memoryWorkspace, err := executors[memoryIndex].NewWorkspace(ctx, &executor.NewWorkspaceRequest{
			MemoryProjectName: getMemoryProjectName(defaultEnvironment.GetID(), defaultEnvironment.GetWorkspace().GetRootDirectory()),
		})
		if err != nil {
			return fmt.Errorf("executor %q: %w", defs.MemoryExecutorID, err)
		}
		config.workspaces = append(config.workspaces, memoryWorkspace)
		memoryEnvironment, err := newMemoryEnvironment(memoryWorkspace, opt.MaxImageBytes)
		if err != nil {
			return fmt.Errorf("executor %q: %w", defs.MemoryExecutorID, err)
		}
		config.environments = append(config.environments, memoryEnvironment)
	}
	// 4. 读取默认工作区的 Skill，合并共享 Skill 后保存。
	var defaultWorkspace workspace.Workspace
	if len(config.environments) > 0 {
		defaultWorkspace = config.environments[0].GetWorkspace()
	}
	skills, skippedOffline, err := loadSkills(ctx, getDefaultExecutorID(config.environments), defaultWorkspace, config.definitions.Skills, config.definitions.DisabledSkillNames)
	if err != nil {
		return err
	}
	config.skills = skills
	config.skillsSkippedOffline = skippedOffline
	return nil
}

// newExecutionEnvironment 用工作区、文件工具和 MCP server 定义创建执行环境。
func newExecutionEnvironment(definition *defs.ExecutorDefinition, executorWorkspace workspace.Workspace, maxImageBytes int,
	usedServers []*mcpclient.ServerDefinition) (executor.ExecutionEnvironment, error) {
	// 1. 创建文件工具，连同 Agent 用到的 MCP server 定义创建执行环境；执行环境只为分给自己的 server 建连接。
	canRunCommands := definition.IsCapable(defs.ExecutorCapabilityCommand)
	var workspaceTools []executor.Tool
	if definition.Kind != defs.ExecutorKindEnvd || definition.IsCapable(defs.ExecutorCapabilityFile) {
		var err error
		workspaceTools, err = newWorkspaceTools(executorWorkspace, maxImageBytes, !canRunCommands || definition.Kind == defs.ExecutorKindVirtual || executorWorkspace.GetPathStyle() == defs.PathStyleWindows)
		if err != nil {
			return nil, err
		}
	}
	opt := executor.NewExecutionEnvironmentOpt(definition.ID, definition.Description, executorWorkspace, workspaceTools...)
	if !canRunCommands {
		usedServers = slices.DeleteFunc(slices.Clone(usedServers), func(server *mcpclient.ServerDefinition) bool { return server.Command != "" })
		opt.WithoutCommands()
	}
	return executor.NewExecutionEnvironment(opt.WithMCPServers(usedServers))
}

// newMemoryEnvironment 校验 memory 工作区并创建执行环境：只读写文件，不跑命令，不挂 MCP。
func newMemoryEnvironment(memoryWorkspace workspace.Workspace, maxImageBytes int) (executor.ExecutionEnvironment, error) {
	// 1. 工作区不是 MemoryWorkspace 时返回错误。
	if _, isMemoryWorkspace := memoryWorkspace.(workspace.MemoryWorkspace); !isMemoryWorkspace {
		return nil, errors.New("workspace is not a MemoryWorkspace")
	}
	// 2. 创建只遍历工作区的文件工具，建不能跑命令的执行环境。
	memoryTools, err := newWorkspaceTools(memoryWorkspace, maxImageBytes, true)
	if err != nil {
		return nil, err
	}
	return executor.NewExecutionEnvironment(
		executor.NewExecutionEnvironmentOpt(defs.MemoryExecutorID, prompt.MemoryExecutorDescription, memoryWorkspace, memoryTools...).WithoutCommands())
}

// newWorkspaceTools 创建同一工作区的文件读写和搜索工具。
func newWorkspaceTools(executorWorkspace workspace.Workspace, maxImageBytes int, isWalkOnly bool) ([]executor.Tool, error) {
	// 1. 创建带图片大小限制的读文件工具、修改文件工具和共用一个搜索器的两个搜索工具。
	readFileTool, err := tools.NewReadFileTool(tools.NewReadFileToolOpt(executorWorkspace).WithMaxImageBytes(maxImageBytes))
	if err != nil {
		return nil, err
	}
	applyPatchTool, err := tools.NewApplyPatchTool(tools.NewApplyPatchToolOpt(executorWorkspace))
	if err != nil {
		return nil, err
	}
	editFileTool, err := tools.NewEditFileTool(tools.NewEditFileToolOpt(executorWorkspace))
	if err != nil {
		return nil, err
	}
	writeFileTool, err := tools.NewWriteFileTool(tools.NewWriteFileToolOpt(executorWorkspace))
	if err != nil {
		return nil, err
	}
	// 2. 按工作区类型创建搜索工具；isWalkOnly 为 true 时只遍历工作区。
	searchOpt := tools.NewSearchToolsOpt(executorWorkspace)
	if isWalkOnly {
		searchOpt.WithWalkOnly()
	}
	searchTools, err := tools.NewSearchTools(searchOpt)
	if err != nil {
		return nil, err
	}
	return append([]executor.Tool{readFileTool, applyPatchTool, editFileTool, writeFileTool}, searchTools...), nil
}

// validateExecutorSettings 校验 Executor ID、默认 Executor 的可用范围，以及 memory 的限制。
func validateExecutorSettings(ctx context.Context, settings, storedSettings defs.ExecutorSettings, executors []executor.Executor) error {
	// 1. 未知 ID 已在旧记录里时只记警告；新加的未知 ID 返回 ErrInvalidExecutorSettings。
	for _, id := range getUnknownExecutorIDs(settings, executors) {
		isStored := id == storedSettings.DefaultExecutorID ||
			(id != settings.DefaultExecutorID && slices.Contains(storedSettings.ExecutorIDs, id))
		if !isStored {
			return fmt.Errorf("%w: unknown executor %q", ErrInvalidExecutorSettings, id)
		}
		telemetry.GetLogger(ctx).Warn("executor in conversation record not found", "openvaala.executor.id", id)
	}
	// 2. 默认 Executor 不在可用范围里时返回 ErrInvalidExecutorSettings。
	if settings.DefaultExecutorID != "" && !settings.IsExecutorAvailable(settings.DefaultExecutorID) {
		return fmt.Errorf("%w: default executor %q is not in executor_ids", ErrInvalidExecutorSettings, settings.DefaultExecutorID)
	}
	// 3. memory 不能当默认 Executor，也不能设目录；可用的 Executor 里除了 memory 还要有别的，项目记忆才有默认 Executor 可对应。
	if settings.DefaultExecutorID == defs.MemoryExecutorID {
		return fmt.Errorf("%w: memory executor cannot be the default", ErrInvalidExecutorSettings)
	}
	if _, found := settings.WorkspaceDirectories[defs.MemoryExecutorID]; found {
		return fmt.Errorf("%w: memory executor has no workspace directory", ErrInvalidExecutorSettings)
	}
	available := getAvailableExecutors(settings, executors)
	if len(available) > 0 && !slices.ContainsFunc(available, func(listed executor.Executor) bool { return listed.GetDefinition().Kind != defs.ExecutorKindMemory }) {
		return fmt.Errorf("%w: no executor can be the default", ErrInvalidExecutorSettings)
	}
	return nil
}

// checkDefaultExecutor 检查默认工作区的根目录，返回所在机器的用户主目录。
func checkDefaultExecutor(ctx context.Context, defaultWorkspace workspace.Workspace) (string, error) {
	// 1. 读取根目录元数据，访问失败或不是目录时返回错误。
	rootDirectory := defaultWorkspace.GetRootDirectory()
	metadata, err := defaultWorkspace.GetMetadata(ctx, rootDirectory, true)
	if err != nil {
		return "", err
	}
	if !metadata.IsDirectory {
		return "", fmt.Errorf("%s is not a directory", rootDirectory)
	}
	// 2. 查询用户主目录；工作区不支持主目录时返回空字符串。
	homeDirectory, err := defaultWorkspace.GetHomeDirectory(ctx)
	if errors.Is(err, errors.ErrUnsupported) {
		return "", nil
	}
	return homeDirectory, err
}

// loadSkills 读取并合并对话发现的 Skill，标记禁用项。
func loadSkills(ctx context.Context, defaultExecutorID string, defaultWorkspace workspace.Workspace, shared []*skill.Skill, disabledNames []string) (skills []*skill.Skill, skippedOffline bool, err error) {
	// 1. 没有默认工作区时只返回共享 Skill，否则检查默认工作区的根目录并取得主目录。
	if defaultWorkspace == nil {
		return mergeSkills(disabledNames, shared), false, nil
	}
	allowed, allowedDirectory := workspace.GetWorkspaceFileAccess(defaultWorkspace)
	if !allowed {
		return mergeSkills(disabledNames, shared), false, nil
	}
	ctx, cancel := workspace.WithEnvdOnline(ctx, defaultWorkspace)
	defer cancel()
	defer func() {
		if context.Cause(ctx) == workspace.ErrEnvdOffline {
			telemetry.GetLogger(ctx).Warn("skip project skills while executor is offline", "executor_id", defaultExecutorID)
			skills, skippedOffline, err = mergeSkills(disabledNames, shared), true, nil
		}
	}()
	homeDirectory, err := checkDefaultExecutor(ctx, defaultWorkspace)
	if err != nil {
		return nil, false, fmt.Errorf("executor %q: %w", defaultExecutorID, err)
	}
	if allowedDirectory != "" && !workspace.IsWorkspacePathWithin(defaultWorkspace, allowedDirectory, homeDirectory) {
		homeDirectory = ""
	}
	// 2. 从默认工作区的项目目录和主目录读取 .agents/skills、.claude/skills。
	projectSkills, err := skill.LoadSkills(ctx, getSkillDirectories(defaultExecutorID, defaultWorkspace, defaultWorkspace.GetRootDirectory()))
	if err != nil {
		return nil, false, err
	}
	var homeSkills []*skill.Skill
	if homeDirectory != "" {
		if homeSkills, err = skill.LoadSkills(ctx, getSkillDirectories(defaultExecutorID, defaultWorkspace, homeDirectory)); err != nil {
			return nil, false, err
		}
	}
	// 3. 按项目、共享、主目录的顺序去重，再排序并标记禁用项。
	return mergeSkills(disabledNames, projectSkills, shared, homeSkills), false, nil
}

// LoadDraftSkills 为草稿对话读取并标记全量 Skill，调用方读取完后关闭临时工作区。
func LoadDraftSkills(ctx context.Context, settings defs.ExecutorSettings, definitions *ConversationDefinitions) ([]*skill.Skill, func(), error) {
	// 1. 向 ExecutorProvider 要没有对话时的列表，补上 local 目录，选出默认 Executor（memory 不算）；没有可用 Executor 时只返回共享 Skill。
	executors, err := definitions.Executors.GetExecutors(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	settings = getFilledExecutorSettings(settings, executors)
	available := slices.DeleteFunc(getAvailableExecutors(settings, executors), func(listed executor.Executor) bool {
		return listed.GetDefinition().Kind == defs.ExecutorKindMemory
	})
	if len(available) == 0 {
		return mergeSkills(definitions.DisabledSkillNames, definitions.Skills), func() {}, nil
	}
	// 2. 打开默认工作区读取 Skill，返回时关闭。
	defaultExecutor := available[0]
	definition := defaultExecutor.GetDefinition()
	defaultWorkspace, err := defaultExecutor.NewWorkspace(ctx, &executor.NewWorkspaceRequest{
		RootDirectory: cmp.Or(settings.WorkspaceDirectories[definition.ID], definition.WorkspaceDirectory),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("executor %q: %w", definition.ID, err)
	}
	skills, _, err := loadSkills(ctx, definition.ID, defaultWorkspace, definitions.Skills, definitions.DisabledSkillNames)
	if err != nil {
		closeWorkspace(ctx, defaultWorkspace)
		return nil, nil, err
	}
	return skills, func() { closeWorkspace(ctx, defaultWorkspace) }, nil
}

// OpenStoredFileWorkspace 按已保存对话的设置只打开选定的文件工作区，不启动 Session；调用方用完关闭。
func OpenStoredFileWorkspace(ctx context.Context, settings defs.ExecutorSettings, executors []executor.Executor, executorID string) (work workspace.Workspace, selectedID, defaultID string, err error) {
	available := getAvailableExecutors(settings, executors)
	// 1. memory 依附默认工作区，不参与默认选择。
	var defaultRoot string
	for _, e := range available {
		d := e.GetDefinition()
		if d.Kind != defs.ExecutorKindMemory {
			defaultID = d.ID
			defaultRoot = cmp.Or(settings.WorkspaceDirectories[d.ID], d.WorkspaceDirectory)
			break
		}
	}
	selectedID = cmp.Or(executorID, defaultID)
	// 2. 持久工作区可在原位置重新打开；已释放的 virtual 工作区无法恢复。
	for _, e := range available {
		d := e.GetDefinition()
		if d.ID != selectedID {
			continue
		}
		request := &executor.NewWorkspaceRequest{RootDirectory: cmp.Or(settings.WorkspaceDirectories[d.ID], d.WorkspaceDirectory)}
		switch d.Kind {
		case defs.ExecutorKindVirtual:
			return nil, "", "", errors.New("virtual workspace is no longer open")
		case defs.ExecutorKindMemory:
			if defaultID == "" {
				return nil, "", "", errors.New("memory workspace has no project")
			}
			request.MemoryProjectName = getMemoryProjectName(defaultID, defaultRoot)
		}
		work, err = e.NewWorkspace(ctx, request)
		return work, selectedID, defaultID, err
	}
	return nil, "", "", fmt.Errorf("unavailable executor %q", selectedID)
}

// ResolveWorkspaceDirectory 解析 Executor 所在机器上的工作区目录。
func ResolveWorkspaceDirectory(ctx context.Context, executors []executor.Executor, executorID, directory, baseDirectory string) (string, error) {
	// 1. 创建临时工作区，返回时关闭连接。
	directoryWorkspace, err := newDirectoryWorkspace(ctx, executors, executorID, baseDirectory)
	if err != nil {
		return "", err
	}
	defer closeWorkspace(ctx, directoryWorkspace)
	// 2. 在临时工作区上解析并校验目录。
	return resolveWorkspaceDirectory(ctx, directoryWorkspace, directory)
}

// GetWorkspaceDirectories 解析并列出 Executor 上一个目录的直接子目录，关闭本次临时工作区。
func GetWorkspaceDirectories(ctx context.Context, executors []executor.Executor,
	executorID, directory, baseDirectory string) (directories *WorkspaceDirectories, err error) {
	// 1. 为连接、路径解析、目录读取和关闭设置十秒期限。
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	directoryWorkspace, err := newDirectoryWorkspace(ctx, executors, executorID, baseDirectory)
	if err != nil {
		return nil, err
	}
	// 2. 取消时关闭本次独占的连接；正常返回也关闭，并等待取消回调结束。
	closed := make(chan struct{})
	stopClosing := context.AfterFunc(ctx, func() {
		closeWorkspace(ctx, directoryWorkspace)
		close(closed)
	})
	defer func() {
		if stopClosing() {
			closeWorkspace(ctx, directoryWorkspace)
		} else {
			<-closed
		}
		if ctx.Err() != nil {
			directories, err = nil, ctx.Err()
		}
	}()
	// 3. 在同一工作区上解析、校验并读取，只保留普通直接子目录。
	directory, err = resolveWorkspaceDirectory(ctx, directoryWorkspace, directory)
	if err != nil {
		return nil, err
	}
	entries, err := directoryWorkspace.ReadDirectory(ctx, directory)
	if err != nil {
		return nil, err
	}
	directories = &WorkspaceDirectories{Directory: directory, Directories: []string{}}
	for _, entry := range entries {
		if entry.IsDirectory {
			directories.Directories = append(directories.Directories, entry.Name)
		}
	}
	return directories, nil
}

// newDirectoryWorkspace 校验可换目录的 Executor 并打开临时工作区。
func newDirectoryWorkspace(ctx context.Context, executors []executor.Executor, executorID, baseDirectory string) (workspace.Workspace, error) {
	// 1. 查找 Executor；未知 ID、virtual 和 memory 类型返回 ErrInvalidExecutorSettings。
	index := slices.IndexFunc(executors, func(listed executor.Executor) bool { return listed.GetDefinition().ID == executorID })
	if index < 0 {
		return nil, fmt.Errorf("%w: unknown executor %q", ErrInvalidExecutorSettings, executorID)
	}
	definition := executors[index].GetDefinition()
	if definition.Kind == defs.ExecutorKindVirtual {
		return nil, fmt.Errorf("%w: executor %q does not support changing directory", ErrInvalidExecutorSettings, executorID)
	}
	if definition.Kind == defs.ExecutorKindMemory {
		return nil, fmt.Errorf("%w: memory executor has no workspace directory", ErrInvalidExecutorSettings)
	}
	// 2. 以 baseDirectory（为空时用定义里的根目录）为根打开临时工作区。
	return executors[index].NewWorkspace(ctx, &executor.NewWorkspaceRequest{RootDirectory: cmp.Or(baseDirectory, definition.WorkspaceDirectory)})
}

// resolveWorkspaceDirectory 在给定工作区上展开路径并校验目录。
func resolveWorkspaceDirectory(ctx context.Context, directoryWorkspace workspace.Workspace, directory string) (string, error) {
	// 1. 按 Executor 所在机器的主目录展开 ~，相对路径接到根目录后面，再清理 . 和 ..，得到绝对路径。
	baseDirectory := directoryWorkspace.GetRootDirectory()
	windows := directoryWorkspace.GetPathStyle() == defs.PathStyleWindows
	if directory == "~" || strings.HasPrefix(directory, "~/") || (windows && strings.HasPrefix(directory, `~\`)) {
		homeDirectory, err := directoryWorkspace.GetHomeDirectory(ctx)
		if err != nil {
			return "", err
		}
		baseDirectory = homeDirectory
		directory = strings.TrimLeft(directory[1:], "/")
		if windows {
			directory = strings.TrimLeft(directory, `\`)
		}
	}
	directory = workspace.GetWorkspaceAbsolutePath(directoryWorkspace, baseDirectory, directory)
	// 2. 确认路径存在且是目录；不存在或不是目录时返回 ErrInvalidExecutorSettings，其他访问错误原样返回。
	metadata, err := directoryWorkspace.GetMetadata(ctx, directory, true)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !metadata.IsDirectory) {
		return "", fmt.Errorf("%w: not a directory: %s", ErrInvalidExecutorSettings, directory)
	}
	if err != nil {
		return "", err
	}
	return directory, nil
}

// closeWorkspaces 关闭对话创建的工作区。
func closeWorkspaces(ctx context.Context, workspaces []workspace.Workspace) {
	// 1. 逐个关闭工作区，记录关闭错误。
	for _, instance := range workspaces {
		if err := instance.Close(); err != nil {
			telemetry.GetLogger(ctx).Warn("close workspace failed", "error", err)
		}
	}
}

// closeWorkspace 关闭一个临时工作区。
func closeWorkspace(ctx context.Context, temporaryWorkspace workspace.Workspace) {
	// 1. 关闭工作区，记录关闭错误。
	if temporaryWorkspace != nil {
		closeWorkspaces(ctx, []workspace.Workspace{temporaryWorkspace})
	}
}

// NewExternalAgentProvider 按定义的类型选择协议驱动。
func NewExternalAgentProvider(definition agent.AgentDefinition) (externalagent.ExternalAgentProvider, error) {
	switch definition.Type {
	case defs.AgentTypeACP:
		if definition.ACP == nil {
			return nil, errors.New("missing ACP command")
		}
		return acp.NewACPAgentProvider(*definition.ACP), nil
	default:
		return nil, fmt.Errorf("unsupported external agent type %q", definition.Type)
	}
}

// newExternalSessionLaunch 按同一套定义、工作位置和会话身份装配驱动；Skill 工作区随本次运行关闭。
func (c *conversationImpl) newExternalSessionLaunch(ctx context.Context, config *conversationConfig, record defs.Session, definition *agent.AgentDefinition, spawn *SpawnAgentParam) (externalagent.ExternalSessionLaunch, error) {
	// 1. 选择外部 Agent 的运行位置和附件目录。
	var launch externalagent.ExternalSessionLaunch
	provider, err := NewExternalAgentProvider(*definition)
	if err != nil {
		return launch, err
	}
	location := record.External
	if (location == nil || location.ExecutorID == "") && record.ParentSessionID != "" {
		parent, _ := c.sessionRecords.Load(record.ParentSessionID)
		location = parent.External
	}
	executorID, cwd, ws, err := resolveExternalSessionWorkspace(config, location, nil)
	if err != nil {
		return launch, err
	}
	selected := config.executors[slices.IndexFunc(config.executors, func(e executor.Executor) bool { return e.GetDefinition().ID == executorID })]
	executorDefinition := selected.GetDefinition()
	directory, err := executor.GetConversationAttachmentDirectory(ctx, ws, executorDefinition, c.opt.DataDirectory, c.id)
	if err != nil {
		return launch, err
	}
	// 2. 装配会话身份、浏览器会话名和协作地址。
	launch = externalagent.ExternalSessionLaunch{
		Ephemeral:           c.opt.Ephemeral,
		Provider:            provider,
		Workspace:           ws,
		ExecutorID:          executorID,
		ExecutorKind:        executorDefinition.Kind,
		Cwd:                 cwd,
		AttachmentDirectory: directory,
		LaunchEnv: map[string]string{
			"OPENVAALA_URL":             c.opt.ServerURL,
			"OPENVAALA_TOKEN":           sessiontoken.Issue(c.opt.SessionTokenSecret.GetToken(), c.id, record.ID),
			"OPENVAALA_CONVERSATION_ID": string(c.id),
			"OPENVAALA_SESSION_ID":      string(record.ID),
		},
	}
	if name := c.id.GetBrowserSessionName(); name != "" {
		launch.LaunchEnv["AGENT_BROWSER_SESSION"] = name
	}
	if c.opt.ServerURL != "" {
		endpoint, err := url.Parse(c.opt.ServerURL)
		if err != nil {
			return launch, err
		}
		switch endpoint.Scheme {
		case "ws":
			endpoint.Scheme = "http"
		case "wss":
			endpoint.Scheme = "https"
		}
		endpoint.Path, endpoint.RawPath, endpoint.RawQuery, endpoint.Fragment = CollaborationMCPPath, "", "", ""
		launch.LocalMCPURL = endpoint.String()
	}
	// 3. 选取初始选项和 MCP 服务，按需打开 Skill 工作区。
	if record.ID == c.rootSessionID {
		launch.InitialOptions = c.opt.InitialOptions
	} else if spawn != nil {
		launch.InitialOptions = spawn.InitialOptions
	}
	for _, server := range getUsedMCPServers([]*agent.AgentDefinition{definition}, config.definitions.MCPServers) {
		if slices.Contains(server.ExecutorIDs, executorID) {
			launch.MCPServers = append(launch.MCPServers, server)
		}
	}
	if slices.Contains(config.definitions.DisabledSkillNames, skill.BuiltinSkillName) {
		return launch, nil
	}
	home, err := ws.GetHomeDirectory(ctx)
	if err == nil {
		launch.SkillWorkspace, err = selected.NewWorkspace(ctx, &executor.NewWorkspaceRequest{RootDirectory: home, Environment: c.opt.Environment})
	}
	if err != nil {
		telemetry.GetLogger(ctx).Warn("external skill workspace unavailable", "error", err)
	}
	return launch, nil
}

// resolveExternalSessionWorkspace 按显式派活位置、继承位置和默认环境选定执行器与目录。
func resolveExternalSessionWorkspace(config *conversationConfig, location *defs.ExternalSession, spawn *SpawnAgentParam) (string, string, workspace.Workspace, error) {
	executorID := getDefaultExecutorID(config.environments)
	var cwd string
	if location != nil {
		executorID = cmp.Or(location.ExecutorID, executorID)
		cwd = location.Cwd
	}
	if spawn != nil {
		if spawn.ExecutorID != "" && spawn.ExecutorID != executorID {
			executorID = spawn.ExecutorID
			cwd = ""
		}
		cwd = cmp.Or(spawn.Cwd, cwd)
	}
	i := slices.IndexFunc(config.environments, func(e executor.ExecutionEnvironment) bool { return e.GetID() == executorID })
	if i < 0 {
		return "", "", nil, fmt.Errorf("external session requires an available executor %q", executorID)
	}
	ws := config.environments[i].GetWorkspace()
	return executorID, cmp.Or(cwd, ws.GetRootDirectory()), ws, nil
}

// CollaborationMCPPath 是会话级协作工具的 HTTP 入口。
const CollaborationMCPPath = "/api/v1/mcp"
