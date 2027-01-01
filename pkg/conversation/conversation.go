package conversation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VaalaCat/llmkit"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/httpclient"
	"github.com/VaalaCat/openvaala/pkg/prompt"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/sessiontoken"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

// Conversation 管理一段对话里的根 Session 和子 Session、子任务结果通知、执行环境、Skill 和客户端登记的 MCP。
type Conversation interface {
	// GetLiveExternalOptions 读取运行实例最近报告的选项，冷会话不启动驱动。
	GetLiveExternalOptions(defs.SessionID) (defs.ExternalOptions, bool)
	// GetExternalOptions 必要时打开目标会话并等首次恢复。
	GetExternalOptions(context.Context, defs.SessionID) (defs.ExternalOptions, error)
	// SetExternalOption 只修改目标外部驱动的选项。
	SetExternalOption(context.Context, defs.SessionID, defs.ExternalOptionSelection) error
	// ReloadExternalSession 按已装配定义和工作区重载单个会话。
	ReloadExternalSession(context.Context, defs.SessionID) error
	// PrepareSessionDetach 标记转出原因并等待旧驱动及回报任务退出。
	PrepareSessionDetach(context.Context, defs.SessionID) (defs.Session, error)
	// FinishSessionDetach 保存新对话入口并通知父会话；目标为空时解除转出状态。
	FinishSessionDetach(context.Context, defs.SessionID, defs.Conversation) (defs.Session, error)
	// BorrowExecutorWorkspace 登记工作区借用，串流随对话关闭取消，调用方结束后须调用 release。
	BorrowExecutorWorkspace(ctx context.Context, executorID string, isStream bool) (work workspace.Workspace, commandCtx context.Context, release func(), err error)
	// GetExecutor 返回对话能使用的 Executor，供创建独立工作区。
	GetExecutor(executorID string) (executor.Executor, error)
	// IsExecutorCommandRunning 对话是否有尚未结束的 Executor 命令？
	IsExecutorCommandRunning() bool
	// SpawnAgent 在来源会话的活动轮上创建子会话。
	SpawnAgent(context.Context, defs.SessionID, *SpawnAgentParam) (SpawnAgentResult, error)
	// SendMessage 将消息交给后代、直接父会话或兄弟会话。
	SendMessage(context.Context, defs.SessionID, *SendMessageParam) (defs.ItemID, error)
	// WaitAgent 等待来源会话收件箱里的消息。
	WaitAgent(context.Context, defs.SessionID, *WaitAgentParam) (WaitAgentResult, error)
	// StopAgent 中断后代会话的活动轮。
	StopAgent(context.Context, defs.SessionID, defs.SessionID) (defs.TurnID, error)
	// ListAgents 按来源范围和实际过滤条件列出会话。
	ListAgents(context.Context, defs.SessionID, *ListAgentsParam) (ListAgentsResult, error)
	// SetSessionAgent 替换一个空闲会话的执行 Agent，保留协作身份。
	SetSessionAgent(context.Context, *SetSessionAgentRequest) (defs.Session, error)
	// UpdateSession 将指定元数据合并到最新会话记录。
	UpdateSession(context.Context, defs.SessionID, SessionUpdate) (defs.Session, error)
	// GetCollaborationTools 获取绑定来源会话的工具执行器。
	GetCollaborationTools(context.Context, defs.SessionID) (executor.ToolExecutor, error)
	// ReadSessionHistory 读取后代 fork 之后的本地历史。
	ReadSessionHistory(context.Context, defs.SessionID, *SessionHistoryParam) (storage.Page[dao.LoggedItem, storage.Ordinal], error)
	// GetSessionHistoryDAO 为历史读取启动目标外部会话；wait 指定是否等首次回放完成。
	GetSessionHistoryDAO(ctx context.Context, id defs.SessionID, wait bool) (dao.Query, bool, error)

	// GetID 返回对话 ID。
	GetID() defs.ConversationID
	// GetRootSessionID 返回根 Session ID。
	GetRootSessionID() defs.SessionID
	// GetSessionSkills 返回 Session 的 Skill 列表，按需包含禁用项；省略 ID 时取根。
	GetSessionSkills(id defs.SessionID, includeDisabled bool) ([]*skill.Skill, error)
	// GetMCPServers 按执行环境顺序返回各 MCP 连接的当前状态，客户端登记的排在最后；还在连接的也直接列出。
	GetMCPServers() []MCPServerInfo
	// Run 启动执行环境和根 Session，串行处理换配置和客户端 MCP 登记，等 Session、连接和工作区全部停止后关闭 events；只能调用一次。
	// events 为 nil 时不发事件，否则调用方要一直读到它关闭；返回根 Session 的错误或停止原因，调用时 ctx 已取消则只做清理并返回 ctx.Err()。
	Run(ctx context.Context, events chan<- ConversationEvent) error
	// HandleInput 向指定 Session 提交输入并返回 ItemID，未指定目标时使用根 Session。
	HandleInput(ctx context.Context, input *ConversationInput) (defs.ItemID, error)
	// InterruptTurn 请求取消根 Session 的活动 Turn，返回它的 ID，不等取消完成；先等根 Session 首次启动，根 Session 没在运行或空闲时返回空。
	InterruptTurn(ctx context.Context) (defs.TurnID, error)
	// SteerInput 将根 Session 的排队用户输入移入指定轮。
	SteerInput(ctx context.Context, itemID defs.ItemID, turnID defs.TurnID) error
	// InterruptTurnWithInput 将根 Session 的排队用户输入置顶并取消指定轮。
	InterruptTurnWithInput(ctx context.Context, turnID defs.TurnID, itemID defs.ItemID) error
	// WithdrawInput 取出根 Session 的完整待处理用户输入组。
	WithdrawInput(ctx context.Context, itemID defs.ItemID) ([]*defs.Item, error)
	// AppendContextItems 把 Item 交给根 Session；先等根 Session 首次启动，对话已停止或正在换配置时返回错误。
	AppendContextItems(ctx context.Context, items []*defs.Item) (err error)
	// CompactContext 请求根 Session 压缩上下文并返回 TurnID，不等压缩完成；先等根 Session 首次启动，忙时返回 session.ErrSessionBusy，已停止时返回错误。
	CompactContext(ctx context.Context) (defs.TurnID, error)
	// IsTerminalBusy 运行中的根或子 Session 是否还有未结束的后台命令？
	IsTerminalBusy() bool
	// IsBusy 对话内是否有活动 Turn、待处理输入或未结束的后台命令？查询失败时返回错误。
	IsBusy(ctx context.Context) (bool, error)
	// IsRestorableFromRecord 对话停止后按记录重新打开，能否回到同样的状态？
	IsRestorableFromRecord() bool
	// ListSessionInfos 按 SessionID 返回全部 Session 的记录、状态、已保存用量和所选模型窗口。
	ListSessionInfos(ctx context.Context) ([]SessionInfo, error)
	// GetSessionDetails 返回本对话中 Session 的模型、环境、Skill 和工具信息；Session 不属于本对话时返回错误。
	GetSessionDetails(ctx context.Context, sessionID defs.SessionID) (SessionDetails, error)
	// SetSessionModel 校验并保存模型和推理强度，通知运行中的 Session 从下个 Turn 起使用；已保存但通知失败时仍返回记录和错误。
	// 没指定强度时，原强度新模型也支持就保留，否则用新模型的默认强度。
	SetSessionModel(ctx context.Context, sessionID defs.SessionID, model defs.ModelSelection) (defs.Session, error)
	// GetExecutorDetails 返回对话在线环境的说明和默认 Executor。
	GetExecutorDetails() ([]ExecutorDetails, string)
	// GetExecutorSettings 返回当前配置的 Executor 设置，已补上 local 目录。
	GetExecutorSettings() defs.ExecutorSettings
	// SetExecutorSettings 按新设置装配配置，交给 Run 停掉旧 Session 和执行环境、重启根 Session，返回补上 local 目录的设置；客户端 MCP 登记保留。
	// 调用方要先确认没有执行中的 Turn；装配失败时旧配置不变，换上后根 Session 启动失败则停止对话并返回错误。
	SetExecutorSettings(ctx context.Context, settings defs.ExecutorSettings) (defs.ExecutorSettings, error)
	// SetDefinitions 按新定义装配配置，空闲时替换，忙时暂存并在空闲后自动替换；isPending 表示仍等待应用。
	// 校验全部 Session 的 Agent 都在新定义里；WithoutExecutors 的对话不装配 Executor 和 Skill。
	SetDefinitions(ctx context.Context, definitions *ConversationDefinitions) (isPending bool, err error)
	// RefreshRecoveredSkills 用最新定义重装配默认机器已恢复的对话；没略过 Skill 的不变。
	RefreshRecoveredSkills(ctx context.Context, definitions *ConversationDefinitions) error
	// SetClientExecutor 登记客户端执行环境；Servers 为空时，只移除同一连接的登记。
	SetClientExecutor(ctx context.Context, registration ClientExecutorRegistration) error
}

// conversationImpl 由 Run 串行处理换配置和客户端 MCP 登记，每个 Session 各有一个 Run 任务和一个事件转发任务。
type conversationImpl struct {
	forkSummary         string
	sessionRecordWrites sync.Mutex // 串行合并绑定、模型和会话元数据。
	// opt 的 Query、Mutation、Environment、MaxImageBytes、WithoutExecutors 整个生命周期都用；Definitions 只用来建初始配置，之后以 config 为准。
	opt           ConversationOpt
	id            defs.ConversationID
	rootSessionID defs.SessionID
	// modelClient 是本对话全部 Session 共用的模型客户端。
	modelClient llmkit.Client
	// config 是当前配置，只由 Run 在全部 Session 任务结束后整份替换；其他任务通过 Load 读取。
	config atomic.Pointer[conversationConfig]
	// pendingConfig 是已装配、等待应用的配置，只由 Run 读写。
	pendingConfig *conversationConfig
	// configApplyTimer 到期后尝试应用 pendingConfig，仍忙时重新计时，只由 Run 读写。
	configApplyTimer *time.Timer
	// environmentsManager 保存稳定环境和客户端环境；启动后只由 Run 更新。
	environmentsManager executor.ExecutionEnvironmentsManager
	// clientMCPRunCancels 按 ExecutorID 保存客户端环境任务；只由 Run 读写。
	clientMCPRunCancels map[string]clientExecutorRun
	// configChanges 是交给 Run 串行处理的换配置请求。
	configChanges chan *configChange
	sessionOpens  chan sessionOpenRequested
	agentChanges  chan sessionAgentRequested
	agentReady    chan sessionAgentReady
	sessionInputs chan sessionInputRequested
	// changingInboxes 仅由对话循环在两个实例交接收件箱期间访问。
	changingInboxes  map[defs.SessionID]*session.SessionInbox
	executions       syncmap.SyncMap[defs.SessionID, *sessionExecution]
	handoffHistory   syncmap.SyncMap[defs.SessionID, *sessionHandoffHistory]
	workspaceBorrows chan executorWorkspaceBorrowRequested
	// executorCommands 记录借出工作区后尚未结束的命令。Run 登记，命令返回时移除。
	executorCommands atomic.Int64
	// pendingReports 记录子任务已结束但父会话还没接收的回报。
	pendingReports atomic.Int64
	// executorStreams 记录随对话关闭取消的工作区串流。
	executorStreams atomic.Int64
	// configBaseRequests 接收 setter 对装配 base 的查询。
	configBaseRequests chan *configBaseRequested
	// clientMCPChanges 是交给 Run 串行处理的客户端 MCP 登记。
	clientMCPChanges chan *clientMCPChange
	// stopped 在 Run 不再处理配置请求和客户端 MCP 登记时关闭。
	stopped chan struct{}

	// sessionRecords 是全部 Session 的持久记录，每次写库后整条替换，不就地修改。
	sessionRecords syncmap.SyncMap[defs.SessionID, defs.Session]
	// runningSessions 是正在运行的 Session 实例。
	runningSessions syncmap.SyncMap[defs.SessionID, session.Session]

	// started 是 Run 只能调用一次的令牌（容量 1）。
	started chan struct{}
	// rootStarted 在根 Session 和有未结束轮次的原生子 Session 初次启动后关闭，启动失败也关。
	rootStarted chan struct{}
	// runCtx 是 Run 创建的对话运行 ctx；stopRun 以停止原因取消它，根 Session 退出或启动失败时调用。
	runCtx  context.Context
	stopRun context.CancelCauseFunc
	// appEvents 是 Run 收到的应用事件通道，nil 时不发事件。
	appEvents chan<- ConversationEvent
	// rootRunErr 由根 Session 的事件转发任务在事件全部转发后（handleSessionStopped）写入，Run 在 tasks.Wait 之后读取；
	// 换配置时根 Session 的退出不写它。
	rootRunErr error
	// tasks 保存每个 Session 的 Run 与事件转发任务，只在 Run 或已有 Session 任务内追加。
	tasks sync.WaitGroup
	// environmentTasks 是当前执行环境的 MCP 连接任务；只由 Run 读写，换配置时和 Run 返回前，在 Session 停完后停止。
	environmentTasks sync.WaitGroup
	// stopEnvironmentRuns 取消 environmentTasks；只由 Run 读写。
	stopEnvironmentRuns context.CancelFunc
	// clientMCPTasks 是客户端登记的 MCP 连接任务，只由 Run 启动，Run 返回前在 Session 停完后取消并等待。
	clientMCPTasks sync.WaitGroup
}

// ConversationOpt 是对话整个生命周期都不变的依赖，加上建对话时的定义。
type ConversationOpt struct {
	Ephemeral bool
	// ForkSummary 是继承的历史正文：原生根会话存入日志，外部根会话随首次输入发送。
	ForkSummary  string
	ForkedFromID defs.ConversationID
	Source       defs.ConversationSource
	// DetachedConversations 用于临时来源对话读取已持久保存的转出目标。
	DetachedConversations dao.ConversationQuery
	ServerURL             string
	DataDirectory         string
	InitialOptions        []defs.ExternalOptionSelection
	// SessionTokenSecret 是签发会话 Token 使用的 serve 令牌。
	SessionTokenSecret *sessiontoken.Secret
	// ModelClient 是本对话共用的模型客户端，须支持并发调用；nil 时创建默认客户端。
	ModelClient llmkit.Client
	Query       dao.Query
	Mutation    dao.Mutation
	// Definitions 是建对话时的定义；之后由 SetDefinitions 整份替换。
	Definitions *ConversationDefinitions
	// Environment 是客户端的环境变量（格式同 os.Environ），只给 local 种类的 Executor 执行命令用；
	// nil 时继承 serve 进程的环境。它只存在内存里，重新装配时沿用。
	Environment []string
	// MaxImageBytes 交给每个执行环境的 read_file，必须大于 0。
	MaxImageBytes int
	// WithoutExecutors 是否不装配 Executor 和 Skill？换定义时也不装配。
	WithoutExecutors    bool
	configApplyInterval time.Duration
}

// WithModelClient 设置本对话使用的模型客户端。
func (opt *ConversationOpt) WithModelClient(client llmkit.Client) *ConversationOpt {
	// 1. 保存客户端并返回配置。
	opt.ModelClient = client
	return opt
}

// CreateConversation 用 conversationID 装配配置并保存新对话，返回还没启动的对话。
func CreateConversation(ctx context.Context, conversationID defs.ConversationID, rootAgentName string, model defs.ModelSelection, settings, storedSettings defs.ExecutorSettings,
	opt *ConversationOpt) (Conversation, error) {
	// 1. 校验依赖，按新旧设置装配配置；旧记录中的未知 Executor 只记警告。
	if err := validateConversationDependencies(opt); err != nil {
		return nil, err
	}
	config, err := newConversationConfig(ctx, conversationID, settings, storedSettings, opt, opt.Definitions, "", nil)
	if err != nil {
		return nil, err
	}
	// 2. 选择根 Agent 和模型，创建尚未启动的对话实例。
	definition, found := config.agentDefinitions[rootAgentName]
	if !found {
		closeWorkspaces(ctx, config.workspaces)
		return nil, newSpawnAgentNotConfiguredError(rootAgentName, config.agentDefinitions)
	}
	selection, err := getRequestedModelSelection(config.models, model, definition)
	if err != nil {
		closeWorkspaces(ctx, config.workspaces)
		return nil, err
	}
	record := defs.Conversation{
		ID:               conversationID,
		ForkedFromID:     opt.ForkedFromID,
		RootSessionID:    defs.NewSessionID(),
		ExecutorSettings: config.settings,
		Source:           opt.Source,
	}
	root := defs.Session{
		ID:             record.RootSessionID,
		ConversationID: record.ID,
		AgentName:      rootAgentName,
		Model:          selection,
	}
	if definition.Type.IsExternal() {
		root.External = &defs.ExternalSession{AgentType: definition.Type}
	}
	c, err := newConversation(record, nil, opt, config)
	if err != nil {
		closeWorkspaces(ctx, config.workspaces)
		return nil, err
	}
	// 3. 保存根 Session，读回存储分配的更新时间。
	if err := opt.Mutation.SetSession(ctx, root); err != nil {
		closeWorkspaces(ctx, config.workspaces)
		return nil, fmt.Errorf("create Conversation %s root %s: %w", record.ID, root.ID, err)
	}
	root, _, err = opt.Query.GetSession(ctx, record.ID, record.RootSessionID)
	if err != nil {
		closeWorkspaces(ctx, config.workspaces)
		return nil, fmt.Errorf("read saved root Session %s: %w", record.RootSessionID, err)
	}
	c.sessionRecords.Store(root.ID, root)
	// 4. 保存原生根会话的首条历史摘要，或设置外部根会话首次输入的摘要，再保存对话记录。
	if opt.ForkSummary != "" {
		if root.External != nil {
			c.forkSummary = prompt.FormatChatHistorySummary(opt.ForkSummary)
		} else if _, err := opt.Mutation.AppendItems(ctx, record.ID, root.ID, &defs.Item{
			ID:             defs.NewItemID(),
			Kind:           defs.ItemContextSummary,
			ContextSummary: &defs.ContextSummary{Text: opt.ForkSummary},
		}); err != nil {
			closeWorkspaces(ctx, config.workspaces)
			return nil, fmt.Errorf("save fork history of Session %s: %w", root.ID, err)
		}
	}
	if err := opt.Mutation.SetConversation(ctx, record); err != nil {
		closeWorkspaces(ctx, config.workspaces)
		return nil, fmt.Errorf("create Conversation %s; root %s saved: %w", record.ID, root.ID, err)
	}
	return c, nil
}

// GetConversation 按已保存的对话记录读取全部 Session、装配配置，返回还没启动的对话。
func GetConversation(ctx context.Context, record defs.Conversation, storedSettings defs.ExecutorSettings, opt *ConversationOpt) (Conversation, error) {
	// 1. 校验依赖和根 Session 的对话归属、父级信息。
	if err := validateConversationDependencies(opt); err != nil {
		return nil, err
	}
	id := record.ID
	ctx = defs.ContextWithSessionCtxMeta(ctx, defs.SessionCtxMeta{ConversationID: id})
	root, found, err := opt.Query.GetSession(ctx, id, record.RootSessionID)
	if err != nil {
		return nil, err
	}
	if !found || root.ConversationID != id || root.ParentSessionID != "" || root.ParentTurnID != "" || root.ParentCallID != "" {
		return nil, errors.New("stored Conversation root relationship is invalid")
	}
	// 2. 读取全部 Session 并校验父子关系。
	var records []defs.Session
	for sessionRecord, err := range opt.Query.ScanSessions(ctx, id, storage.Order{Direction: storage.DirectionAsc}) {
		if err != nil {
			return nil, err
		}
		// 首轮批次可能已经落盘，而交接元数据尚未来得及清除。
		if h := sessionRecord.AgentHandoff; h != nil && sessionRecord.External == nil {
			for item, err := range opt.Query.ScanItems(ctx, id, sessionRecord.ID, storage.DirectionDesc) {
				if err != nil {
					return nil, err
				}
				if item.Kind != defs.ItemAgentChange {
					continue
				}
				if h.ChangeID == item.ID {
					sessionRecord.AgentHandoff = nil
					if err := opt.Mutation.SetSession(ctx, sessionRecord); err != nil {
						return nil, err
					}
				}
				break
			}
		}
		records = append(records, sessionRecord)
	}
	if err := validateSessionTree(record, records); err != nil {
		return nil, err
	}
	// 3. 按记录设置装配配置，校验各 Session 的 Agent，再创建尚未启动的对话实例。
	config, err := newConversationConfig(ctx, record.ID, record.ExecutorSettings, storedSettings, opt, opt.Definitions, root.ID, records)
	if err != nil {
		return nil, err
	}
	c, err := newConversation(record, records, opt, config)
	if err != nil {
		closeWorkspaces(ctx, config.workspaces)
		return nil, err
	}
	// 4. 在启动对话循环前恢复前任的只读历史，驱动等待不占用运行中的对话循环。
	for _, saved := range records {
		if h := saved.AgentHandoff; h != nil && h.PreviousExternal != nil {
			if _, err := c.getHandoffHistory(ctx, config, saved); err != nil {
				for _, opened := range records {
					c.releaseHandoffHistory(opened.ID)
				}
				closeWorkspaces(ctx, config.workspaces)
				return nil, err
			}
		}
	}
	return c, nil
}

// newConversation 用已校验的记录和配置创建对话实例。
func newConversation(record defs.Conversation, records []defs.Session, opt *ConversationOpt, config *conversationConfig) (*conversationImpl, error) {
	// 1. 登记已装配的稳定环境，再创建共享模型客户端和运行通道。
	environmentsManager := executor.NewExecutionEnvironmentsManager()
	if _, err := environmentsManager.SetStatic(getDefaultExecutorID(config.environments), config.environments); err != nil {
		return nil, err
	}
	c := &conversationImpl{
		opt:                 *opt,
		id:                  record.ID,
		rootSessionID:       record.RootSessionID,
		modelClient:         opt.ModelClient,
		environmentsManager: environmentsManager,
		clientMCPRunCancels: make(map[string]clientExecutorRun),
		configChanges:       make(chan *configChange),
		sessionOpens:        make(chan sessionOpenRequested),
		agentChanges:        make(chan sessionAgentRequested),
		agentReady:          make(chan sessionAgentReady),
		sessionInputs:       make(chan sessionInputRequested),
		changingInboxes:     make(map[defs.SessionID]*session.SessionInbox),
		workspaceBorrows:    make(chan executorWorkspaceBorrowRequested),
		configBaseRequests:  make(chan *configBaseRequested),
		clientMCPChanges:    make(chan *clientMCPChange),
		stopped:             make(chan struct{}),
		started:             make(chan struct{}, 1),
		rootStarted:         make(chan struct{}),
	}
	c.opt.ForkSummary = ""
	if c.opt.configApplyInterval == 0 {
		c.opt.configApplyInterval = time.Second
	}
	if c.modelClient == nil {
		c.modelClient = llmkit.NewClient(llmkit.ClientOptions{HTTPClient: httpclient.NewHTTPClient(httpclient.NewHTTPClientOpt())})
	}
	// 2. 保存初始配置和各 Session 记录。
	c.config.Store(config)
	for _, value := range records {
		c.sessionRecords.Store(value.ID, value)
	}
	return c, nil
}

// GetID 返回对话 ID。
func (c *conversationImpl) GetID() defs.ConversationID {
	// 1. 返回保存的对话 ID。
	return c.id
}

// GetRootSessionID 返回根 Session ID。
func (c *conversationImpl) GetRootSessionID() defs.SessionID {
	// 1. 返回保存的根 Session ID。
	return c.rootSessionID
}

// GetExecutorSettings 返回当前配置的 Executor 设置。
func (c *conversationImpl) GetExecutorSettings() defs.ExecutorSettings {
	// 1. 读取当前配置已补全 local 目录的 Executor 设置。
	return c.config.Load().settings
}

// GetSessionSkills 按已应用的对话配置和会话绑定的 Agent 返回 Skill 目录。
func (c *conversationImpl) GetSessionSkills(id defs.SessionID, includeDisabled bool) ([]*skill.Skill, error) {
	// 1. 找到 Session 及其 Agent 定义。
	if id == "" {
		id = c.rootSessionID
	}
	record, found := c.sessionRecords.Load(id)
	if !found {
		return nil, fmt.Errorf("session %s does not belong to conversation %s", id, c.id)
	}
	config := c.config.Load()
	definition := config.agentDefinitions[record.AgentName]
	if definition == nil {
		return nil, newAgentNotConfiguredError(record)
	}
	// 2. 按 Agent 白名单选择目录项，再按输入目录规则补内置 Skill。
	selected := skill.GetSkillsByNames(definition.SkillNames, config.skills, includeDisabled)
	return c.getInputSkills(selected, config.definitions.DisabledSkillNames, includeDisabled)
}

// getInputSkills 为对话的输入目录补上内置 Skill。
func (c *conversationImpl) getInputSkills(selected []*skill.Skill, disabledNames []string, includeDisabled bool) ([]*skill.Skill, error) {
	// 1. 未装配 Executor 的对话没有输入 Skill，其余按查询范围补内置项。
	if c.opt.WithoutExecutors {
		return nil, nil
	}
	return skill.WithBuiltinSkill(selected, disabledNames, includeDisabled)
}

// GetMCPServers 返回环境和客户端登记的 MCP 连接信息。
func (c *conversationImpl) GetMCPServers() []MCPServerInfo {
	// 1. 按执行环境顺序收集 MCP 连接。
	environments, _ := c.environmentsManager.GetEnvironments()
	var servers []MCPServerInfo
	for _, environment := range environments {
		for _, info := range environment.GetMCPServers() {
			servers = append(servers, MCPServerInfo{
				ExecutorID:     environment.GetID(),
				ConnectionInfo: info,
			})
		}
	}
	return servers
}

// Run 启动执行环境、根 Session 和有未结束轮次的原生子 Session，处理请求直到对话停止。
func (c *conversationImpl) Run(ctx context.Context, events chan<- ConversationEvent) error {
	// 1. 占用单次启动令牌，重复调用时返回错误；创建对话运行 ctx。
	select {
	case c.started <- struct{}{}:
	default:
		return errors.New("Conversation Run can only be called once")
	}
	ctx = defs.ContextWithSessionCtxMeta(ctx, defs.SessionCtxMeta{ConversationID: c.id})
	c.runCtx, c.stopRun = context.WithCancelCause(ctx)
	defer c.stopRun(nil)
	// 2. 调用时 ctx 已取消：关闭 rootStarted、stopped、工作区和 events，返回 ctx 的错误。
	if err := ctx.Err(); err != nil {
		close(c.rootStarted)
		close(c.stopped)
		closeWorkspaces(ctx, c.config.Load().workspaces)
		if events != nil {
			close(events)
		}
		return err
	}
	logger := telemetry.GetLogger(ctx)
	logger.Info("conversation started")
	c.appEvents = events

	// 3. 启动执行环境和根 Session，再启动对话里各层有未结束轮次的原生子 Session。
	config := c.config.Load()
	config.sessionsCtx, config.stopSessions = context.WithCancelCause(c.runCtx)
	c.startEnvironments(config.environments)
	root, _ := c.sessionRecords.Load(c.rootSessionID)
	_, startErr := c.startSession(root, nil)
	if startErr != nil {
		c.stopRun(startErr)
	} else {
		for _, record := range c.sessionRecords.Values() {
			if record.ID == root.ID || record.External != nil {
				continue
			}
			if err := c.startUnfinishedSession(config.sessionsCtx, record); err != nil {
				logger.Warn("could not resume child session", "session_id", record.ID, "error", err)
			}
		}
	}
	close(c.rootStarted)
	// 4. 串行处理换配置和客户端 MCP 登记，直到对话 ctx 取消或根 Session 退出。
	for c.runCtx.Err() == nil {
		var configApplyDue <-chan time.Time
		if c.configApplyTimer != nil {
			configApplyDue = c.configApplyTimer.C
		}
		select {
		case <-c.runCtx.Done():
		case request := <-c.sessionInputs:
			c.handleSessionInput(request)
		case request := <-c.agentChanges:
			c.handleAgentChange(request)
		case ready := <-c.agentReady:
			// 新实例成功接收全部待办后，才归还后续输入的投递权。
			err := ready.instance.SetAgentPaused(c.runCtx, false)
			if err == nil {
				delete(c.changingInboxes, ready.id)
				if execution, ok := c.executions.Load(ready.id); ok {
					execution.replacing.Store(false)
				}
			}
			ready.reply <- err
		case request := <-c.sessionOpens:
			if c.changingInboxes[request.record.ID] != nil {
				request.reply <- sessionOpenReply{err: session.ErrSessionBusy}
				continue
			}
			record, _ := c.sessionRecords.Load(request.record.ID)
			instance, err := c.startSession(record, request.spawn)
			request.reply <- sessionOpenReply{instance, err}
		case request := <-c.workspaceBorrows:
			c.handleExecutorWorkspaceBorrow(request)
		case request := <-c.configBaseRequests:
			base := c.pendingConfig
			if base == nil {
				base = c.config.Load()
			}
			request.reply <- base
		case change := <-c.configChanges:
			if len(c.changingInboxes) > 0 {
				closeWorkspaces(c.runCtx, change.next.workspaces)
				change.reply <- configChangeReply{err: session.ErrSessionBusy}
				continue
			}
			c.handleConfigChange(change)
		case <-configApplyDue:
			if _, err := c.applyPendingConfig(true); err != nil {
				logger.Warn("apply pending conversation configuration failed", "error", err)
			}
		case change := <-c.clientMCPChanges:
			change.reply <- c.handleClientMCPChange(change.registration)
		}
	}
	// 5. 停止接收请求，等全部 Session 任务结束，再停止执行环境和客户端 MCP 连接，最后关闭 events。
	close(c.stopped)
	if c.configApplyTimer != nil {
		c.configApplyTimer.Stop()
	}
	if c.pendingConfig != nil {
		closeWorkspaces(c.runCtx, c.pendingConfig.workspaces)
		c.pendingConfig = nil
	}
	c.tasks.Wait()
	for _, history := range c.handoffHistory.Values() {
		if history.close != nil {
			_ = history.close()
		}
	}
	c.stopEnvironments(c.config.Load())
	for _, run := range c.clientMCPRunCancels {
		run.cancel()
	}
	c.clientMCPTasks.Wait()
	if events != nil {
		close(events)
	}
	// 6. 优先返回根 Session 的启动错误，其次是根 Session.Run 的错误，最后是对话的停止原因。
	runErr := context.Cause(c.runCtx)
	if c.rootRunErr != nil {
		runErr = c.rootRunErr
	}
	if startErr != nil {
		runErr = startErr
	}
	logConversationStopped(logger, runErr)
	return runErr
}

// handleConfigChange 校验装配 base，接收新配置并尝试应用，回复是否仍等待空闲。
func (c *conversationImpl) handleConfigChange(change *configChange) {
	// 1. 装配 base 已被替换时，关闭新配置的工作区，回复 errConfigChanged。
	base := c.pendingConfig
	if base == nil {
		base = c.config.Load()
	}
	if change.next.definitions.Revision < base.definitions.Revision {
		closeWorkspaces(c.runCtx, change.next.workspaces)
		change.reply <- configChangeReply{isPending: c.pendingConfig != nil}
		return
	}
	if change.base != base {
		closeWorkspaces(c.runCtx, change.next.workspaces)
		change.reply <- configChangeReply{err: errConfigChanged}
		return
	}
	if !change.deferIfBusy && c.IsExecutorCommandRunning() {
		closeWorkspaces(c.runCtx, change.next.workspaces)
		change.reply <- configChangeReply{err: session.ErrSessionBusy}
		return
	}
	// 2. 关闭被替换的备用工作区，接收并尝试应用新配置。
	if c.pendingConfig != nil {
		closeWorkspaces(c.runCtx, c.pendingConfig.workspaces)
	}
	c.pendingConfig = change.next
	isPending, err := c.applyPendingConfig(change.deferIfBusy)
	change.reply <- configChangeReply{isPending: isPending, err: err}
}

// applyPendingConfig 按 Session 状态延期，或停止旧 Session 和环境，应用待用配置并重启根 Session。
func (c *conversationImpl) applyPendingConfig(deferIfBusy bool) (isPending bool, err error) {
	// 1. 对话已停止时返回停止原因；没有待用配置时返回。
	if err := c.runCtx.Err(); err != nil {
		return false, context.Cause(c.runCtx)
	}
	if len(c.changingInboxes) > 0 && c.pendingConfig != nil {
		if c.configApplyTimer != nil {
			c.configApplyTimer.Reset(c.opt.configApplyInterval)
		}
		return true, nil
	}
	if c.pendingConfig == nil {
		return false, nil
	}
	// 2. reload 检查所有运行 Session；忙碌或查询失败时保留配置并安排下一次尝试。
	if deferIfBusy {
		ctx, cancel := context.WithTimeout(c.runCtx, time.Second)
		defer cancel()
		if busy, err := c.IsBusy(ctx); err != nil || ctx.Err() != nil || busy || c.executorStreams.Load() > 0 {
			if c.configApplyTimer == nil {
				c.configApplyTimer = time.NewTimer(c.opt.configApplyInterval)
			} else {
				c.configApplyTimer.Reset(c.opt.configApplyInterval)
			}
			return true, nil
		}
	}
	// 3. 停止计时，检查等待期间新增的 Session；候选缺少所需 Agent 时关闭候选并保留运行配置。
	if c.configApplyTimer != nil {
		c.configApplyTimer.Stop()
		c.configApplyTimer = nil
	}
	next := c.pendingConfig
	c.pendingConfig = nil
	for _, record := range c.sessionRecords.Values() {
		if _, found := next.agentDefinitions[record.AgentName]; !found {
			closeWorkspaces(c.runCtx, next.workspaces)
			return false, newAgentNotConfiguredError(record)
		}
	}
	// 4. 换上稳定环境，取消与稳定环境撞名的客户端任务。
	removedIDs, err := c.environmentsManager.SetStatic(getDefaultExecutorID(next.environments), next.environments)
	if err != nil {
		closeWorkspaces(c.runCtx, next.workspaces)
		return false, err
	}
	for _, executorID := range removedIDs {
		c.clientMCPRunCancels[executorID].cancel()
		delete(c.clientMCPRunCancels, executorID)
	}
	// 5. 以 errConversationReconfiguring 取消旧 Session，等全部任务结束后停止旧环境。
	current := c.config.Load()
	current.stopSessions(errConversationReconfiguring)
	c.tasks.Wait()
	c.stopEnvironments(current)
	// 6. 换上新配置，启动执行环境和根 Session；对话已取消时不再启动，根 Session 启动失败时停止对话。
	next.sessionsCtx, next.stopSessions = context.WithCancelCause(c.runCtx)
	c.config.Store(next)
	if err := c.runCtx.Err(); err != nil {
		return false, context.Cause(c.runCtx)
	}
	c.startEnvironments(next.environments)
	root, _ := c.sessionRecords.Load(c.rootSessionID)
	if root.External == nil {
		if _, err := c.startSession(root, nil); err != nil {
			c.stopRun(err)
			return false, err
		}
	}
	// 外部根会话在下次读历史、订阅或投递输入时按绑定重开。
	// 7. 发出新模型目录、Agent 默认模型和 Executor 设置。
	c.sendEvent(&ConversationReconfigured{
		Models:             next.models,
		AgentDefaultModels: getAgentDefaultModels(next.definitions.Agents),
		ExecutorSettings:   next.settings,
	})
	return false, nil
}

// handleClientMCPChange 更新客户端执行环境及其连接任务。
func (c *conversationImpl) handleClientMCPChange(registration ClientExecutorRegistration) error {
	executorID, connectionID := registration.ExecutorID, registration.ConnectionID
	// 1. 只注销仍属于这条连接的登记。
	if len(registration.Servers) == 0 {
		if c.environmentsManager.RemoveDynamic(executorID, connectionID) {
			c.clientMCPRunCancels[executorID].cancel()
			delete(c.clientMCPRunCancels, executorID)
		}
		return nil
	}
	// 2. 构造环境并尝试发布，失败时保留原登记。
	if executorID == "" || connectionID == "" {
		return fmt.Errorf("%w: client executor registration requires an executor ID and a connection ID", ErrInvalidExecutorSettings)
	}
	connections, err := newClientMCPConnections(registration.Servers)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutorSettings, err)
	}
	environment, err := executor.NewExecutionEnvironment(
		executor.NewExecutionEnvironmentOpt(executorID, registration.Description, nil).
			WithoutCommands().AsDynamic().WithMCPConnections(connections...))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutorSettings, err)
	}
	if err := c.environmentsManager.SetDynamic(environment, connectionID); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutorSettings, err)
	}
	// 3. 取消旧任务并启动新环境；对话关闭时等 Session 停止后再取消客户端环境任务。
	if previous, found := c.clientMCPRunCancels[executorID]; found {
		previous.cancel()
	}
	runCtx, cancel := context.WithCancel(telemetry.ContextWithAttrs(context.WithoutCancel(c.runCtx), telemetry.ExecutorID(executorID)))
	run := clientExecutorRun{connectionID: connectionID, cancel: cancel}
	c.clientMCPRunCancels[executorID] = run
	c.clientMCPTasks.Go(func() {
		if err := environment.Run(runCtx); err != nil && !errors.Is(err, context.Canceled) {
			telemetry.GetLogger(runCtx).Warn("client executor MCP connections stopped", "connection_id", run.connectionID, "error", err)
		}
	})
	return nil
}

// startEnvironments 启动各执行环境的 MCP 连接任务。
func (c *conversationImpl) startEnvironments(environments []executor.ExecutionEnvironment) {
	// 1. 创建不随对话 ctx 取消的执行环境 ctx，为每个执行环境启动 MCP 连接任务。
	environmentCtx, cancel := context.WithCancel(context.WithoutCancel(c.runCtx))
	c.stopEnvironmentRuns = cancel
	for _, environment := range environments {
		environmentLogCtx := telemetry.ContextWithAttrs(environmentCtx, telemetry.ExecutorID(environment.GetID()))
		c.environmentTasks.Go(func() {
			// 连接意外断开时记警告，后续工具调用返回 mcp_server_unavailable。
			if err := environment.Run(environmentLogCtx); err != nil && !errors.Is(err, context.Canceled) {
				telemetry.GetLogger(environmentLogCtx).Warn("executor MCP connections stopped", "error", err)
			}
		})
	}
}

// stopEnvironments 停止当前执行环境的 MCP 连接任务，再关闭这套配置的工作区。
func (c *conversationImpl) stopEnvironments(config *conversationConfig) {
	// 1. 取消并等待执行环境的 MCP 连接任务，再关闭这套配置的工作区。
	c.stopEnvironmentRuns()
	c.environmentTasks.Wait()
	closeWorkspaces(c.runCtx, config.workspaces)
}

// SetExecutorSettings 装配并替换对话的 Executor 设置。
func (c *conversationImpl) SetExecutorSettings(ctx context.Context, settings defs.ExecutorSettings) (defs.ExecutorSettings, error) {
	// 1. 按新设置和最新定义装配配置；装配期间 base 被替换时重试，成功时返回补上 local 目录的设置。
	ctx = defs.ContextWithSessionCtxMeta(ctx, defs.SessionCtxMeta{ConversationID: c.id})
	for {
		base, err := c.getConfigBase(ctx)
		if err != nil {
			return defs.ExecutorSettings{}, err
		}
		next, err := newConversationConfig(ctx, c.id, settings, base.settings, &c.opt, base.definitions, c.rootSessionID, c.sessionRecords.Values())
		if err != nil {
			return defs.ExecutorSettings{}, err
		}
		_, err = c.applyConfig(ctx, base, next, false)
		if errors.Is(err, errConfigChanged) {
			continue
		}
		if err != nil {
			return defs.ExecutorSettings{}, err
		}
		return next.settings, nil
	}
}

// SetDefinitions 按新定义重新装配配置，交给 Run 应用或暂存到空闲时应用。
func (c *conversationImpl) SetDefinitions(ctx context.Context, definitions *ConversationDefinitions) (isPending bool, err error) {
	return c.setDefinitions(ctx, definitions, false)
}

// RefreshRecoveredSkills 复用普通配置更新，只补上装配时略过的项目 Skill。
func (c *conversationImpl) RefreshRecoveredSkills(ctx context.Context, definitions *ConversationDefinitions) error {
	_, err := c.setDefinitions(ctx, definitions, true)
	return err
}

// setDefinitions 按对话已有设置和本次定义重新装配。
func (c *conversationImpl) setDefinitions(ctx context.Context, definitions *ConversationDefinitions, onlyRecoveredSkills bool) (isPending bool, err error) {
	// 1. 按新定义和最新设置装配配置；装配期间 base 被替换时重试。
	ctx = defs.ContextWithSessionCtxMeta(ctx, defs.SessionCtxMeta{ConversationID: c.id})
	for {
		base, err := c.getConfigBase(ctx)
		if err != nil {
			return false, err
		}
		if definitions.Revision < base.definitions.Revision {
			return false, nil
		}
		if onlyRecoveredSkills && (!base.skillsSkippedOffline || workspace.IsEnvdWorkspaceOffline(base.environments[0].GetWorkspace())) {
			return false, nil
		}
		next, err := newConversationConfig(ctx, c.id, base.settings, base.settings, &c.opt, definitions, c.rootSessionID, c.sessionRecords.Values())
		if err != nil {
			return false, err
		}
		if isPending, err := c.applyConfig(ctx, base, next, true); !errors.Is(err, errConfigChanged) {
			return isPending, err
		}
	}
}

// getConfigBase 经 Run 查询下一次装配使用的配置，有待用配置时返回待用配置。
func (c *conversationImpl) getConfigBase(ctx context.Context) (*conversationConfig, error) {
	// 1. 提交查询，或返回对话停止、调用方取消的错误。
	request := &configBaseRequested{reply: make(chan *conversationConfig, 1)}
	select {
	case c.configBaseRequests <- request:
	case <-c.stopped:
		return nil, fmt.Errorf("Conversation has stopped: %w", context.Cause(c.runCtx))
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// 2. Run 收到请求后等待回复。
	return <-request.reply, nil
}

// applyConfig 向 Run 提交换配置请求并等待回复。
func (c *conversationImpl) applyConfig(ctx context.Context, base, next *conversationConfig, deferIfBusy bool) (isPending bool, err error) {
	// 1. 提交装配好的配置；提交前对话已停止或调用方取消时，关闭新配置的工作区并返回错误。
	change := &configChange{
		base:        base,
		next:        next,
		deferIfBusy: deferIfBusy,
		reply:       make(chan configChangeReply, 1),
	}
	select {
	case c.configChanges <- change:
	case <-c.stopped:
		closeWorkspaces(ctx, next.workspaces)
		return false, fmt.Errorf("Conversation has stopped: %w", context.Cause(c.runCtx))
	case <-ctx.Done():
		closeWorkspaces(ctx, next.workspaces)
		return false, ctx.Err()
	}
	// 2. Run 收到请求后等待它回复，不再因调用方取消而中断。
	result := <-change.reply
	return result.isPending, result.err
}

// SetClientExecutor 将登记交给 Run，等登记完成后返回。
func (c *conversationImpl) SetClientExecutor(ctx context.Context, registration ClientExecutorRegistration) error {
	change := &clientMCPChange{
		registration: registration,
		reply:        make(chan error),
	}
	// 1. 提交前对话停止或调用方取消时返回错误。
	select {
	case c.clientMCPChanges <- change:
	case <-c.stopped:
		return fmt.Errorf("Conversation has stopped: %w", context.Cause(c.runCtx))
	case <-ctx.Done():
		return ctx.Err()
	}
	// 2. Run 收到登记后等待它回复。
	return <-change.reply
}

// HandleInput 向指定 Session 提交应用发来的消息，返回接收的 ItemID。
func (c *conversationImpl) HandleInput(ctx context.Context, input *ConversationInput) (defs.ItemID, error) {
	// 1. 校验发送方为用户或 Agent，等待根 Session 首次启动。
	if input == nil || input.From == nil || (input.From.Kind != defs.IdentityUser && input.From.Kind != defs.IdentityAgent) {
		return "", errors.New("conversation input requires a user or agent sender")
	}
	select {
	case <-c.rootStarted:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	// 2. 使用已有实例；子 Session 尚未运行时按保存的记录打开。
	id := cmp.Or(input.SessionID, c.rootSessionID)
	// 3. 保留消息身份和 InputID，由目标会话接收、去重并决定补充方式。
	item := &defs.Item{
		ID:   defs.NewItemID(),
		Kind: defs.ItemMessage,
		Message: &defs.Message{
			From: input.From.Clone(),
			To: &defs.Address{
				Kind: defs.IdentityAgent,
				ID:   string(id),
			},
			Content: cloneContent(input.Content),
		},
	}
	return c.submitSessionInput(ctx, id, &session.SessionInput{
		Mode:    input.Mode,
		Item:    item,
		InputID: input.InputID,
	})
}

// InterruptTurn 请求取消根 Session 的活动 Turn。
func (c *conversationImpl) InterruptTurn(ctx context.Context) (defs.TurnID, error) {
	// 1. 等根 Session 首次启动；根 Session 没在运行时返回空，否则提交取消请求。
	select {
	case <-c.rootStarted:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	root, found := c.runningSessions.Load(c.rootSessionID)
	if !found {
		return "", nil
	}
	return root.InterruptTurn(ctx)
}

// CompactContext 请求根 Session 执行一次上下文压缩。
func (c *conversationImpl) CompactContext(ctx context.Context) (defs.TurnID, error) {
	// 1. 等根 Session 首次启动；根 Session 没在运行时返回错误，否则提交压缩请求。
	select {
	case <-c.rootStarted:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	root, found := c.runningSessions.Load(c.rootSessionID)
	if !found {
		return "", errors.New("Conversation root Session is not running")
	}
	return root.CompactContext(ctx)
}

// AppendContextItems 把注入的 Item 交给根 Session，写在它的下一个 Turn 的输入之前。
func (c *conversationImpl) AppendContextItems(ctx context.Context, items []*defs.Item) (err error) {
	// 1. 等待根 Session 首次启动并查找运行实例。
	select {
	case <-c.rootStarted:
	case <-ctx.Done():
		return ctx.Err()
	}
	root, found := c.runningSessions.Load(c.rootSessionID)
	if !found {
		return errors.New("Conversation root Session is not running")
	}
	// 2. 将 Item 交给根 Session。
	return root.AppendContextItems(ctx, items)
}

// IsBusy 对话内是否有活动 Turn、待处理输入或未结束的后台命令？
func (c *conversationImpl) IsBusy(ctx context.Context) (bool, error) {
	// 1. 检查需要等到执行结束的工作区命令。
	if c.executorCommands.Load() > 0 {
		return true, nil
	}
	// 2. 向各 Session 查询执行状态与待处理输入，再检查它的后台命令。
	for _, instance := range c.runningSessions.Values() {
		if external, ok := instance.(*conversationExternalSession); ok {
			if _, restoring := external.GetHistoryDAO(); restoring {
				return true, nil
			}
		}
		status, err := instance.GetStatus(ctx)
		if err != nil {
			return false, err
		}
		if status.State == session.SessionStateRunning || status.PendingInputCount != 0 ||
			status.PendingContextItemCount != 0 || instance.IsTerminalBusy() {
			return true, nil
		}
	}
	return c.pendingReports.Load() != 0, nil
}

// IsTerminalBusy 对话内运行的 Session 是否还有未结束的后台命令？
func (c *conversationImpl) IsTerminalBusy() bool {
	// 1. 逐个询问运行中的 Session，有一个还有未结束的后台命令就算忙。
	return slices.ContainsFunc(c.runningSessions.Values(), session.Session.IsTerminalBusy)
}

// IsRestorableFromRecord 对话停止后按记录重新打开，能否回到同样的状态？
func (c *conversationImpl) IsRestorableFromRecord() bool {
	// 1. 不带 Executor 的对话，记录里没有这个选择。
	if c.opt.WithoutExecutors {
		return false
	}
	// 2. 默认 Executor 是第一个环境；它是 virtual 时文件只在内存里。
	config := c.config.Load()
	if len(config.environments) == 0 {
		return true
	}
	defaultID := config.environments[0].GetID()
	index := slices.IndexFunc(config.executors, func(listed executor.Executor) bool { return listed.GetDefinition().ID == defaultID })
	return index < 0 || config.executors[index].GetDefinition().Kind != defs.ExecutorKindVirtual
}

// ListSessionInfos 按 SessionID 返回全部 Session 的查询信息。
func (c *conversationImpl) ListSessionInfos(ctx context.Context) ([]SessionInfo, error) {
	// 1. 查询全部 Session 的执行状态、已保存用量和模型窗口。
	return c.getSessionInfos(ctx, c.sessionRecords.Values())
}

// GetSessionDetails 返回 Session 的模型、Executor、Skill 和可用工具信息。
func (c *conversationImpl) GetSessionDetails(ctx context.Context, sessionID defs.SessionID) (SessionDetails, error) {
	// 1. 查找 Session 和对应 Agent 定义，缺失时返回错误。
	record, found := c.sessionRecords.Load(sessionID)
	if !found {
		return SessionDetails{}, fmt.Errorf("Session %s is not in Conversation %s", sessionID, c.id)
	}
	config := c.config.Load()
	definition, found := config.agentDefinitions[record.AgentName]
	if !found {
		return SessionDetails{}, newAgentNotConfiguredError(record)
	}
	if record.External != nil {
		instance, err := c.getExternalSession(ctx, record)
		if err != nil {
			return SessionDetails{}, err
		}
		if err := instance.waitForHistory(ctx); err != nil {
			return SessionDetails{}, err
		}
		record, _ = c.sessionRecords.Load(record.ID)
		details := SessionDetails{ConversationID: c.id, Session: record, Executors: newExecutorDetails(config.environments, config.executors)}
		if state := instance.state.Load(); state != nil {
			details.MCPServers = state.MCPServers
			details.Capabilities = new(state.Capabilities)
		}
		return details, nil
	}
	// 2. 合并协作工具和附加工具，汇总 Executor、Skill 和模型可见的工具定义（含已连接的 MCP 工具）。
	collaborationTools, err := newCollaborationTools(c, record, config.definitions, definition)
	if err != nil {
		return SessionDetails{}, err
	}
	environments, defaultID := c.environmentsManager.GetEnvironments()
	model, _, found := defs.GetSelectedModel(config.models, record.Model, definition.Model)
	toolDefinitions, err := getSessionToolDefinitions(ctx, environments, defaultID, definition, model.GetHarnessToolProfile(), append(collaborationTools, config.extraTools...))
	if err != nil {
		return SessionDetails{}, err
	}
	details := SessionDetails{
		ConversationID: c.id,
		Session:        record,
		Executors:      newExecutorDetails(config.environments, config.executors),
		Skills:         getSkillNames(skill.GetSkillsByNames(definition.SkillNames, config.skills, false)),
		Tools:          toolDefinitions,
	}
	// 3. 所选模型存在时填写公开模型信息和压缩模型，否则两者留空。
	if found {
		details.Model = model.ClonePublic()
		details.CompactModel = defs.GetCompactModel(config.models, definition.CompactModel, model).ClonePublic()
	}
	return details, nil
}

// SetSessionModel 保存 Session 的模型选择，通知运行实例并返回保存后的记录。
func (c *conversationImpl) SetSessionModel(ctx context.Context, sessionID defs.SessionID, model defs.ModelSelection) (defs.Session, error) {
	// 1. 校验 Session 和模型存在，选择受支持的推理强度。
	record, found := c.sessionRecords.Load(sessionID)
	if !found {
		return defs.Session{}, fmt.Errorf("Session %s is not in Conversation %s: %w", sessionID, c.id, ErrSessionNotFound)
	}
	config := c.config.Load()
	effortOnly := model.Ref == (defs.ModelRef{}) && model.ReasoningEffort != ""
	if record.External != nil {
		if !effortOnly && model.Ref.ProviderID != record.AgentName {
			return defs.Session{}, errors.New("cannot switch agent in an existing session")
		}
		instance, err := c.getExternalSession(ctx, record)
		if err != nil {
			return defs.Session{}, err
		}
		if err = instance.waitForHistory(ctx); err != nil {
			return defs.Session{}, err
		}
		var thought *defs.ExternalOptionGroup
		if model.ReasoningEffort != "" {
			thought = instance.state.Load().Options.Thought
			if thought == nil || !slices.ContainsFunc(thought.Options, func(option defs.ExternalOptionChoice) bool {
				return option.Value == model.ReasoningEffort
			}) {
				return defs.Session{}, fmt.Errorf("unsupported reasoning effort %q for external agent %s", model.ReasoningEffort, record.AgentName)
			}
		}
		if !effortOnly {
			if err = instance.SetOption(ctx, defs.ExternalOptionSelection{Kind: "model", Value: model.Ref.ModelID}); err != nil {
				return defs.Session{}, err
			}
		}
		if thought != nil {
			if err = instance.SetOption(ctx, defs.ExternalOptionSelection{Kind: thought.Kind, ID: thought.ID, Value: model.ReasoningEffort}); err != nil {
				return defs.Session{}, err
			}
		}
		record, _ = c.sessionRecords.Load(sessionID)
		return record, nil
	}
	if effortOnly {
		model.Ref = record.Model.Ref
		if model.Ref == (defs.ModelRef{}) {
			definition := config.agentDefinitions[record.AgentName]
			if definition == nil {
				return defs.Session{}, newAgentNotConfiguredError(record)
			}
			model.Ref = definition.Model
		}
	}
	if def := config.agentDefinitions[model.Ref.ProviderID]; def != nil && def.Type.IsExternal() {
		return defs.Session{}, errors.New("cannot switch agent in an existing session")
	}
	definition, found := config.models[model.Ref]
	if !found {
		return defs.Session{}, fmt.Errorf("model %s is not configured", model.Ref)
	}
	selection, err := newModelSelection(definition, model.ReasoningEffort, record.Model.ReasoningEffort)
	if err != nil {
		return defs.Session{}, err
	}
	// 2. 先保存 Session 记录，再替换内存记录。
	record, err = c.saveSessionUpdate(ctx, sessionID, SessionUpdate{}, &selection, nil)
	if err != nil {
		return defs.Session{}, err
	}
	// 3. 通知运行实例；通知失败时仍返回已保存的记录和错误。
	if instance, found := c.runningSessions.Load(sessionID); found {
		if err := instance.SelectModel(ctx, selection); err != nil {
			return record, fmt.Errorf("notify Session %s of model %s: %w", sessionID, selection.Ref, err)
		}
	}
	return record, nil
}

// startUnfinishedSession 核对最近一轮及已分配输入，启动有未结束轮次的原生 Session。
func (c *conversationImpl) startUnfinishedSession(ctx context.Context, record defs.Session) error {
	// 1. 以 metadata 为准；没有 running 记录时，只恢复已经分配给新轮的输入。
	latest, err := c.opt.Query.GetLatestLoggedTurn(ctx, c.id, record.ID)
	if err != nil {
		return err
	}
	if latest == nil || latest.Status != defs.TurnStatusRunning {
		checkpoint, err := c.opt.Query.GetSessionCheckpoint(ctx, c.id, record.ID)
		if err != nil {
			return err
		}
		if checkpoint == nil || checkpoint.TurnInputs == nil || latest != nil && checkpoint.TurnInputs.TurnID == latest.ID {
			return nil
		}
	}
	// 2. 由 Session 按原 TurnID 恢复；有用户停止请求的轮只做收尾。
	_, err = c.startSession(record, nil)
	return err
}

// startSession 返回 Session 的运行实例；没在运行时新建实例并启动它的 Run 和事件转发任务。
func (c *conversationImpl) startSession(record defs.Session, spawn *SpawnAgentParam) (session.Session, error) {
	return c.startSessionAgent(record, spawn, false)
}

// startSessionAgent 根据持久绑定创建单个实例，交接中的实例在接管收件箱前不开轮。
func (c *conversationImpl) startSessionAgent(record defs.Session, spawn *SpawnAgentParam, paused bool) (session.Session, error) {
	// 1. 已在运行时返回现有实例，否则检查这套配置的 Session 还没停止、Agent 在目录里。
	if err := c.detachedSessionError(c.runCtx, record); err != nil {
		return nil, err
	}
	if instance, found := c.runningSessions.Load(record.ID); found {
		return instance, nil
	}
	config := c.config.Load()
	if config.sessionsCtx.Err() != nil {
		return nil, fmt.Errorf("Conversation Sessions have stopped: %w", context.Cause(config.sessionsCtx))
	}
	agentDefinition, found := config.agentDefinitions[record.AgentName]
	if !found {
		return nil, newAgentNotConfiguredError(record)
	}
	var instance session.Session
	var lastSavedOrdinal storage.Ordinal
	var skillWorkspace workspace.Workspace
	runCtx := config.sessionsCtx
	var external *conversationExternalSession
	var err error
	if err := validateSessionAgentType(record, agentDefinition); err != nil {
		return nil, err
	}
	var change *defs.AgentChange
	if h := record.AgentHandoff; h != nil {
		history, err := c.getHandoffHistory(config.sessionsCtx, config, record)
		if err != nil {
			return nil, err
		}
		lastSavedOrdinal, err = dao.GetLastOrdinal(config.sessionsCtx, history.query, c.id, record.ID)
		if err != nil {
			return nil, err
		}
		change = &defs.AgentChange{PreviousAgent: h.PreviousAgent, Agent: record.AgentName}
		if h.PreviousExternal != nil {
			change.HandoffSummary = &history.summary
		}
	}
	if record.External != nil {
		launch, launchErr := c.newExternalSessionLaunch(config.sessionsCtx, config, record, agentDefinition, spawn)
		if launchErr != nil {
			return nil, launchErr
		}
		external = &conversationExternalSession{
			stopped: make(chan struct{}), ready: make(chan struct{}),
		}
		var summary string
		if record.ID == c.rootSessionID {
			summary = c.forkSummary
			c.forkSummary = ""
		}
		if change != nil {
			history, _ := c.handoffHistory.Load(record.ID)
			summary = prompt.FormatAgentHandoff(*change, history.summary)
		}
		if paused {
			launch.InitialOptions = nil
			if spawn != nil {
				launch.InitialOptions = spawn.InitialOptions
			}
		}
		external.ExternalSession, err = externalagent.NewExternalSession(&externalagent.ExternalSessionOpt{
			AgentType:   agentDefinition.Type,
			Session:     record,
			Launch:      launch,
			ForkSummary: summary,
			AgentPaused: paused,
			Inbox:       session.SessionInboxOpt{Query: c.opt.Query, Mutation: c.opt.Mutation},
		})
		if err != nil {
			closeWorkspace(config.sessionsCtx, launch.SkillWorkspace)
			return nil, err
		}
		runCtx, external.cancel = context.WithCancel(config.sessionsCtx)
		skillWorkspace = launch.SkillWorkspace
		instance = external
	} else {
		// 3. 读取最新模型并登记原生实例；期间保存模型的请求等待同一把记录锁。
		c.sessionRecordWrites.Lock()
		latest, _ := c.sessionRecords.Load(record.ID)
		record.Model = latest.Model
		var nativeOrdinal storage.Ordinal
		instance, nativeOrdinal, err = c.newNativeSession(config, record, agentDefinition, spawn != nil && !paused, paused, change)
		if change == nil {
			lastSavedOrdinal = nativeOrdinal
		}
		if err != nil {
			c.sessionRecordWrites.Unlock()
			return nil, err
		}
	}
	running, loaded := c.runningSessions.LoadOrStore(record.ID, instance)
	if external == nil {
		c.sessionRecordWrites.Unlock()
	}
	if loaded {
		if external != nil {
			external.cancel()
			closeWorkspace(config.sessionsCtx, skillWorkspace)
		}
		return running, nil
	}
	runCtx, cancel := context.WithCancelCause(runCtx)
	execution := &sessionExecution{cancel: cancel, done: make(chan struct{})}
	execution.replacing.Store(paused)
	c.executions.Store(record.ID, execution)
	// 4. 先发出 ConversationSessionStarted，再启动 Session.Run 和事件转发任务。
	c.sendEvent(&ConversationSessionStarted{
		Session:          record,
		LastSavedOrdinal: lastSavedOrdinal,
		Restoring:        external != nil && record.AgentHandoff == nil,
	})
	events := make(chan session.SessionEvent)
	runErrs := make(chan error, 1)
	c.tasks.Go(func() {
		runErrs <- instance.Run(runCtx, events)
	})
	c.tasks.Go(func() {
		c.routeSessionEvents(config, record, external, events)
		err := <-runErrs
		if execution.replacing.Load() || errors.Is(context.Cause(runCtx), errAgentReplaced) {
			c.runningSessions.DeleteIf(record.ID, func(running session.Session) bool { return running == instance })
		} else {
			c.handleSessionStopped(config, record, instance, err)
		}
		cancel(nil)
		c.executions.DeleteIf(record.ID, func(other *sessionExecution) bool { return execution == other })
		defer close(execution.done)
		if external != nil {
			external.cancel()
			close(external.stopped)
		}
	})
	return instance, nil
}

// newNativeSession 按原生模型和工具装配 Session，并取得本次启动的日志游标。
func (c *conversationImpl) newNativeSession(config *conversationConfig, record defs.Session, agentDefinition *agent.AgentDefinition, isSpawned, paused bool, change *defs.AgentChange) (session.Session, storage.Ordinal, error) {
	if !isSpawned && record.ID != c.rootSessionID {
		if _, err := getAgentDefaultModel(config.models, agentDefinition); err != nil {
			return nil, 0, err
		}
	}
	// 2. 复制 Agent 定义，根会话先追加主 Agent 指令，再依次追加 Skill、执行环境、记忆规则和 Session 身份说明。
	definition := *agentDefinition
	if record.ParentSessionID == "" && definition.RootInstructions != "" {
		definition.Instructions += "\n" + definition.RootInstructions
	}
	skills := skill.GetSkillsByNames(definition.SkillNames, config.skills, false)
	if skillInstructions := prompt.FormatSkillInstructions(skills); skillInstructions != "" {
		definition.Instructions += "\n" + skillInstructions
	}
	inputSkills, err := c.getInputSkills(skills, config.definitions.DisabledSkillNames, false)
	if err != nil {
		return nil, 0, err
	}
	if executorInstructions := prompt.FormatExecutorInstructions(newExecutorPromptEntries(config.environments, config.executors)); executorInstructions != "" {
		definition.Instructions += "\n" + executorInstructions
	}
	if slices.ContainsFunc(config.environments, isMemoryEnvironment) {
		definition.Instructions += "\n" + prompt.FormatMemoryInstructions()
	}
	definition.Instructions += "\n" + prompt.FormatSessionIdentity(record)
	// 3. 合并协作工具和附加工具，创建 Session 配置并按日志最新序号确定 SessionStart hook 的来源。
	collaborationTools, err := newCollaborationTools(c, record, config.definitions, &definition)
	if err != nil {
		return nil, 0, err
	}
	opt := session.NewSessionOpt(record, c.opt.Query, c.opt.Mutation, c.modelClient, &definition)
	opt.AgentPaused = paused
	opt.AgentChange = change
	opt.Models = config.models
	opt.Environments = config.environments
	opt.AgentTools = append(collaborationTools, config.extraTools...)
	opt.EnvironmentsManager = c.environmentsManager
	opt.Skills = inputSkills

	opt.Hooks = config.hooks
	lastSavedOrdinal, err := dao.GetLastOrdinal(config.sessionsCtx, c.opt.Query, c.id, record.ID)
	if err != nil {
		return nil, 0, err
	}
	// 从外部切回的子会话可能还没有原生日志，首次开轮时补上协作来源。
	if lastSavedOrdinal == 0 && record.ParentSessionID != "" && change != nil {
		opt.ForkParent = record.ParentSessionID
	}
	opt.HookStartSource = getHookStartSource(record, lastSavedOrdinal, isSpawned)
	instance, err := session.NewSession(opt)
	return instance, lastSavedOrdinal, err
}

// routeSessionEvents 把 Session 事件转发给应用，子 Session 的 Turn 结束时通知父 Session。
func (c *conversationImpl) routeSessionEvents(config *conversationConfig, record defs.Session, external *conversationExternalSession, events <-chan session.SessionEvent) {
	// 1. 逐条转发事件；子 Session 的 Turn 结束时，按它启动时的配置把结果通知父 Session。
	var bindingErr error
	for event := range events {
		var delivered *session.SessionAgentDelivered
		switch value := event.(type) {
		case *session.SessionAgentDelivered:
			delivered = value
		case *session.SessionItemsSaved:
			if external == nil && record.AgentHandoff != nil {
				for _, logged := range value.Items {
					if logged.Item.Kind == defs.ItemAgentChange {
						delivered = &session.SessionAgentDelivered{LastSavedOrdinal: int64(logged.Ordinal)}
						break
					}
				}
			}
		}
		if delivered != nil {
			latest, _ := c.sessionRecords.Load(record.ID)
			latest.AgentHandoff = nil
			if err := c.saveAgentRecord(context.WithoutCancel(config.sessionsCtx), latest); err != nil {
				c.stopRun(err)
				continue
			}
			record.AgentHandoff = nil
			c.releaseHandoffHistory(record.ID)
			if external == nil {
				c.sendEvent(&ConversationSessionEvent{SessionID: record.ID, Event: delivered})
			}
		}
		switch value := event.(type) {
		case *session.SessionExternalBindingUpdated:
			_, err := c.saveSessionUpdate(context.WithoutCancel(config.sessionsCtx), record.ID, SessionUpdate{}, nil, &value.Binding)
			if value.Saved != nil {
				value.Saved <- err
				if err != nil {
					continue
				}
			} else if err != nil {
				bindingErr = fmt.Errorf("save external Session binding: %w", err)
				c.stopRun(bindingErr)
				continue
			}
		case *session.SessionExternalStateUpdated:
			external.state.Store(value)
		case *session.SessionHistoryRestored:
			if bindingErr != nil {
				value.Err = errors.Join(bindingErr, value.Err)
			}
			external.restoreErr = value.Err
			close(external.ready)
		}
		c.sendEvent(&ConversationSessionEvent{
			SessionID: record.ID,
			Event:     event,
		})
		if finished, ok := event.(*session.SessionTurnFinished); ok && c.isTurnNeedReport(record, finished.InputItems) && (external == nil || !external.detaching.Load()) {
			child, _ := c.sessionRecords.Load(record.ID)
			c.notifyParent(config, child, newSubagentResultMessage(child, finished))
		}
	}
}

// isTurnNeedReport 子 Agent 这一轮结束后是否需要向父 Agent 汇报？
func (c *conversationImpl) isTurnNeedReport(record defs.Session, inputs []*defs.Item) bool {
	// 1. 根会话没有父 Agent，子会话仅接收兄弟来信时不汇报。
	if record.ID == c.rootSessionID {
		return false
	}
	for _, input := range inputs {
		if input.Message == nil || input.Message.AgentSender == nil || input.Message.AgentSender.Relation != defs.AgentRelationSibling {
			return true
		}
	}
	return len(inputs) == 0
}

// sendEvent 把事件发给应用。
func (c *conversationImpl) sendEvent(event ConversationEvent) {
	// 1. Run 收到的 events 不为 nil 时发送，否则丢弃。
	if c.appEvents != nil {
		c.appEvents <- event
	}
}

// handleSessionStopped 发送 Session 停止事件并移除运行实例。
func (c *conversationImpl) handleSessionStopped(config *conversationConfig, record defs.Session, instance session.Session, err error) {
	// 1. 向应用发送 Session 停止事件。
	c.sendEvent(&ConversationSessionStopped{
		SessionID: record.ID,
		Err:       err,
	})
	// 2. 根 Session 不是因换配置退出时，记下 Run 的错误，以退出原因停止对话，再移除实例。
	if record.ID == c.rootSessionID && !errors.Is(context.Cause(config.sessionsCtx), errConversationReconfiguring) {
		c.rootRunErr = err
		cause := errors.New("root Session exited")
		if err != nil {
			cause = fmt.Errorf("root Session %s exited: %w", record.ID, err)
		}
		c.stopRun(cause)
		c.runningSessions.DeleteIf(record.ID, func(running session.Session) bool { return running == instance })
		return
	}
	if external, ok := instance.(*conversationExternalSession); ok && external.detaching.Load() {
		return
	}
	// 3. 移除已停止的实例；这套配置的 Session 还没停止时，向父 Session 发送异常退出消息。
	c.runningSessions.DeleteIf(record.ID, func(running session.Session) bool { return running == instance })
	if config.sessionsCtx.Err() != nil {
		return
	}
	record, _ = c.sessionRecords.Load(record.ID)
	c.notifyParent(config, record, newAgentMessage(record, record.ParentSessionID, defs.AgentRelationChild,
		fmt.Sprintf("子任务 %s 异常退出：%v", record.ID, err)))
}

// SteerInput 将排队用户输入交给根 Session 移入指定轮。
func (c *conversationImpl) SteerInput(ctx context.Context, itemID defs.ItemID, turnID defs.TurnID) error {
	// 1. 等待根 Session 首次启动并查找运行实例。
	select {
	case <-c.rootStarted:
	case <-ctx.Done():
		return ctx.Err()
	}
	root, found := c.runningSessions.Load(c.rootSessionID)
	if !found {
		return errors.New("Conversation root Session is not running")
	}
	// 2. 将操作交给根 Session。
	return root.SteerInput(ctx, itemID, turnID)
}

// InterruptTurnWithInput 将优先输入和指定轮交给根 Session。
func (c *conversationImpl) InterruptTurnWithInput(ctx context.Context, turnID defs.TurnID, itemID defs.ItemID) error {
	// 1. 等待根 Session 首次启动并查找运行实例。
	select {
	case <-c.rootStarted:
	case <-ctx.Done():
		return ctx.Err()
	}
	root, found := c.runningSessions.Load(c.rootSessionID)
	if !found {
		return errors.New("Conversation root Session is not running")
	}
	// 2. 将操作交给根 Session。
	return root.InterruptTurnWithInput(ctx, turnID, itemID)
}

// WithdrawInput 从根 Session 取出待处理用户输入组。
func (c *conversationImpl) WithdrawInput(ctx context.Context, itemID defs.ItemID) ([]*defs.Item, error) {
	// 1. 等待根 Session 首次启动并查找运行实例。
	select {
	case <-c.rootStarted:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	root, found := c.runningSessions.Load(c.rootSessionID)
	if !found {
		return nil, errors.New("Conversation root Session is not running")
	}
	// 2. 将操作交给根 Session。
	return root.WithdrawInput(ctx, itemID)
}

// GetSessionHistoryDAO 为原生会话返回所在对话的库，外部会话按需启动并按读取方式等待历史。
func (c *conversationImpl) GetSessionHistoryDAO(ctx context.Context, id defs.SessionID, wait bool) (dao.Query, bool, error) {
	record, found := c.sessionRecords.Load(id)
	if !found {
		return nil, false, fmt.Errorf("Session %s is not in Conversation %s", id, c.id)
	}
	if record.AgentHandoff != nil {
		if history, ok := c.handoffHistory.Load(id); ok {
			return history.query, false, nil
		}
		if _, err := c.getOrOpenSession(ctx, record, nil); err != nil {
			return nil, false, err
		}
		if history, ok := c.handoffHistory.Load(id); ok {
			return history.query, false, nil
		}
		record, _ = c.sessionRecords.Load(id)
	}
	if record.External == nil {
		return c.opt.Query, false, nil
	}
	select {
	case <-c.rootStarted:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	run, err := c.getExternalSession(ctx, record)
	if err != nil {
		return nil, false, err
	}
	if wait {
		if err = run.waitForHistory(ctx); err != nil {
			return nil, false, err
		}
	}
	query, restoring := run.GetHistoryDAO()
	if query == nil && !restoring {
		return nil, false, errors.New("external session has stopped")
	}
	return query, restoring, nil
}

// getExternalSession 借用已有实例，冷会话由对话循环在当前配置下启动。
func (c *conversationImpl) getExternalSession(ctx context.Context, record defs.Session) (*conversationExternalSession, error) {
	if record.External == nil {
		return nil, fmt.Errorf("%w for native sessions", externalagent.ErrExternalUnsupported)
	}
	instance, err := c.getOrOpenSession(ctx, record, nil)
	if err != nil {
		return nil, err
	}
	ext, ok := instance.(*conversationExternalSession)
	latest, _ := c.sessionRecords.Load(record.ID)
	if !ok || latest.AgentName != record.AgentName || latest.External == nil || record.External.SessionID != "" && record.External.SessionID != latest.External.SessionID {
		return nil, session.ErrSessionBusy
	}
	return ext, nil
}

// getOrOpenSession 复用运行实例，冷启动经对话循环与配置替换、停止按序交接。
func (c *conversationImpl) getOrOpenSession(ctx context.Context, record defs.Session, spawn *SpawnAgentParam) (session.Session, error) {
	if record.DetachedConversationID == "" {
		if instance, ok := c.runningSessions.Load(record.ID); ok {
			if ext, ok := instance.(*conversationExternalSession); ok && ext.detaching.Load() {
				return nil, session.ErrSessionBusy
			}
			return instance, nil
		}
	}
	request := sessionOpenRequested{record: record, spawn: spawn, reply: make(chan sessionOpenReply, 1)}
	select {
	case c.sessionOpens <- request:
		result := <-request.reply
		return result.instance, result.err
	case <-c.stopped:
		return nil, context.Cause(c.runCtx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// waitForHistory 等待首次恢复完成，向调用方报告后端返回的错误。
func (s *conversationExternalSession) waitForHistory(ctx context.Context) error {
	select {
	case <-s.ready:
		return s.restoreErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// detachedSessionError 按新对话的实际根 ID 生成旧会话跳转提示。
func (c *conversationImpl) detachedSessionError(ctx context.Context, record defs.Session) error {
	if record.DetachedConversationID != "" {
		query := c.opt.DetachedConversations
		if query == nil {
			query = c.opt.Query
		}
		target, found, err := query.GetConversation(ctx, record.DetachedConversationID)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("detached Conversation %s not found", record.DetachedConversationID)
		}
		return NewSessionDetachedError(target)
	}
	return nil
}

// GetLiveExternalOptions 只读活动驱动最近发布的一份不可变选项。
func (c *conversationImpl) GetLiveExternalOptions(id defs.SessionID) (defs.ExternalOptions, bool) {
	running, _ := c.runningSessions.Load(id)
	if ext, ok := running.(*conversationExternalSession); ok {
		if state := ext.state.Load(); state != nil {
			return state.Options, true
		}
	}
	return defs.ExternalOptions{}, false
}

func (c *conversationImpl) getReadyExternalSession(ctx context.Context, id defs.SessionID) (*conversationExternalSession, error) {
	record, err := c.getCollaborationSource(ctx, id)
	if err != nil {
		return nil, err
	}
	ext, err := c.getExternalSession(ctx, record)
	if err != nil {
		return nil, err
	}
	return ext, ext.waitForHistory(ctx)
}

// GetExternalOptions 等首次 Ready 后读取会话实际选项。
func (c *conversationImpl) GetExternalOptions(ctx context.Context, id defs.SessionID) (defs.ExternalOptions, error) {
	ext, err := c.getReadyExternalSession(ctx, id)
	if err != nil {
		return defs.ExternalOptions{}, err
	}
	return ext.state.Load().Options, nil
}

// SetExternalOption 将修改交给同一个运行实例。
func (c *conversationImpl) SetExternalOption(ctx context.Context, id defs.SessionID, selection defs.ExternalOptionSelection) error {
	ext, err := c.getReadyExternalSession(ctx, id)
	if err != nil {
		return err
	}
	return ext.SetOption(ctx, selection)
}

// ReloadExternalSession 用这套配置的定义、Executor、会话身份重新装配启动参数。
func (c *conversationImpl) ReloadExternalSession(ctx context.Context, id defs.SessionID) error {
	ext, err := c.getReadyExternalSession(ctx, id)
	if err != nil {
		return err
	}
	config, err := c.getConfigBase(ctx)
	if err != nil {
		return err
	}
	record, _ := c.sessionRecords.Load(id)
	definition := config.agentDefinitions[record.AgentName]
	if definition == nil {
		return newAgentNotConfiguredError(record)
	}
	if err := validateSessionAgentType(record, definition); err != nil {
		return err
	}
	launch, err := c.newExternalSessionLaunch(ctx, config, record, definition, nil)
	if err != nil {
		return err
	}
	return ext.Reload(ctx, launch)
}

// PrepareSessionDetach 先标明转出，再取消并等到旧实例退出；失败时仍可用原绑定重开。
func (c *conversationImpl) PrepareSessionDetach(ctx context.Context, id defs.SessionID) (defs.Session, error) {
	record, err := c.getCollaborationSource(ctx, id)
	if err != nil {
		return defs.Session{}, err
	}
	if record.External == nil {
		return defs.Session{}, fmt.Errorf("%w for native sessions", externalagent.ErrExternalUnsupported)
	}
	if record.ParentSessionID == "" {
		return defs.Session{}, errors.New("only child sessions can be detached")
	}
	ext, err := c.getExternalSession(ctx, record)
	if err != nil {
		return defs.Session{}, err
	}
	if err = ext.waitForHistory(ctx); err != nil {
		return defs.Session{}, err
	}
	if !ext.detaching.CompareAndSwap(false, true) {
		return defs.Session{}, session.ErrSessionBusy
	}
	ext.cancel()
	<-ext.stopped
	record, _ = c.sessionRecords.Load(id)
	return record, nil
}

// FinishSessionDetach 解除对旧实例的占用；转出成功先保存跳转，再通知父会话，空闲时留到下一轮。
func (c *conversationImpl) FinishSessionDetach(ctx context.Context, id defs.SessionID, target defs.Conversation) (defs.Session, error) {
	defer c.runningSessions.Delete(id)
	if target.ID == "" {
		return defs.Session{}, nil
	}
	child, err := c.saveSessionUpdate(ctx, id, SessionUpdate{detachedConversationID: target.ID}, nil, nil)
	if err != nil {
		return defs.Session{}, err
	}
	notice := prompt.FormatDetachedAgentNotice(child, target)
	msg := newAgentMessage(child, child.ParentSessionID, defs.AgentRelationChild, notice)
	msg.Message.AgentSender.DetachedConversationID = target.ID
	msg.Message.AgentSender.DetachedSessionID = target.RootSessionID
	parent, _ := c.sessionRecords.Load(child.ParentSessionID)
	instance, err := c.getOrOpenSession(ctx, parent, nil)
	var status session.SessionStatus
	if err == nil {
		status, err = instance.GetStatus(ctx)
	}
	if err == nil {
		if status.ActiveTurnID == "" {
			err = instance.AppendContextItems(ctx, []*defs.Item{msg})
		} else {
			_, err = c.submitSessionInput(ctx, parent.ID, &session.SessionInput{Mode: session.SessionInputModeSteer, Item: msg})
		}
	}
	if err != nil {
		telemetry.GetLogger(ctx).Warn("notify parent of detached session failed", "session", id, "error", err)
	}
	return child, nil
}
