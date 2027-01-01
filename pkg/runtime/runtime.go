// Package runtime 提供一个进程内 OpenVaala 的公开根入口：按 ConversationID 路由多个对话并订阅其事件。
package runtime

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VaalaCat/openvaala/internal/envdlink"

	"github.com/VaalaCat/llmkit"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/sessiontoken"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	storagesqlite "github.com/VaalaCat/openvaala/pkg/storage/sqlite"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/terminal"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"
)

// Runtime 保存共享定义和运行中的对话，按 ConversationID 处理对话操作与订阅。
// 对话的装配、设置更新和客户端 MCP 登记在调用方 goroutine 里执行，运行表与定义只由 Runtime 事件循环修改。
type Runtime interface {
	// GetEnvdConnections 返回 Runtime 管理的反向连接。
	GetEnvdConnections() envdlink.EnvdConnections
	// ListBrowserSessions 查询已打开对话中指定执行器的浏览器会话。
	ListBrowserSessions(ctx context.Context, params *ListBrowserSessionsParams) (result *ListBrowserSessionsResult, err error)
	// AttachBrowser 接入指定浏览器会话，按请求打开页面。
	AttachBrowser(ctx context.Context, params *AttachBrowserParams) (attachment BrowserAttachment, err error)
	// ControlBrowser 在指定执行器上执行浏览器操作。
	ControlBrowser(ctx context.Context, params *ControlBrowserParams) (err error)
	// RunDesktop 在指定 Executor 上运行一次桌面接入，结束时关闭流。
	RunDesktop(ctx context.Context, params *AttachDesktopParams, stream io.ReadWriteCloser, preview DesktopPreview) error
	// GetAgentOptions 按定义和工作位置读取或刷新选项。
	GetAgentOptions(context.Context, AgentOptionsRequest) (defs.ExternalOptions, error)
	// ListExternalSessions 分页列举可导入会话。
	ListExternalSessions(context.Context, ExternalSessionsRequest) (ExternalSessionsResult, error)
	// PreviewExternalSession 获取所选会话首末用户消息。
	PreviewExternalSession(context.Context, ExternalSessionRequest) (externalagent.ExternalSessionPreview, error)
	// ImportSession 从外部绑定新建持久对话。
	ImportSession(context.Context, ImportSessionRequest) (defs.Conversation, error)
	// DetachSession 将外部子会话转到一个新的根会话。
	DetachSession(context.Context, defs.ConversationID, defs.SessionID) (defs.Conversation, error)
	// GetCollaborationConversation 打开对话并返回拥有会话协作规则的实例。
	GetCollaborationConversation(context.Context, defs.ConversationID) (conversation.Conversation, error)
	// UpdateSession 保存会话标签、后台状态和任务名称，并通知订阅者。
	UpdateSession(context.Context, defs.ConversationID, defs.SessionID, conversation.SessionUpdate) (defs.Session, error)
	// ListFiles 列出会话目录中的文件和子目录。
	ListFiles(ctx context.Context, params *ListFilesParams) (*ListFilesResult, error)
	// ReadFile 读取会话文件及其保存基线。
	ReadFile(ctx context.Context, params *ReadFileParams) (*ReadFileResult, error)
	// WriteFile 比较磁盘基线并保存文本。
	WriteFile(ctx context.Context, params *WriteFileParams) (*WriteFileResult, error)
	// GetGitStatus 列出会话工作目录的 Git 改动。
	GetGitStatus(ctx context.Context, params *GitStatusParams) (*GitStatusResult, error)
	// Exec 在指定 Executor 的工作区运行命令并等待其退出。
	Exec(context.Context, *ExecutorExecRequest) (ExecutorExecResult, error)
	// CopyExecutorFile 在同一 Runtime 的两个 Executor 之间复制文件。
	CopyExecutorFile(ctx context.Context, request *ExecutorCopyFileRequest, progress func(copied, total int64)) (workspace.FileCopyResult, error)
	// Run 运行到上下文结束，停止并等待全部对话和交互终端后返回；只能调用一次。需要运行实例的方法在 Run 启动前等待，Run 返回后返回 ErrRuntimeStopped。
	Run(ctx context.Context) error
	// IsIdle 全部已打开对话是否都没有运行中的 Turn 或后台命令，也没有没结束的交互终端？包括子 Agent；Runtime 已停止时返回 ErrRuntimeStopped。
	IsIdle(ctx context.Context) (bool, error)

	// CreateConversation 按 Agent、模型、Executor 设置和环境创建并启动对话。
	CreateConversation(ctx context.Context, request *CreateConversationRequest) (defs.Conversation, error)
	// OpenConversation 对话已打开时返回最新记录，否则按记录里的设置装配并启动；同一对话同时打开只装配一次，记录不存在返回 ErrConversationNotFound。
	OpenConversation(ctx context.Context, request *OpenConversationRequest) (defs.Conversation, error)
	// CloseConversation 关闭空闲对话并保留已保存历史；活动 Turn、待处理输入或后台命令返回 session.ErrSessionBusy，未打开返回 nil。
	// 临时和未保存对话被丢弃；独立交互终端不关闭。调用方应串行协调同一对话的输入与关闭。
	CloseConversation(ctx context.Context, request *CloseConversationRequest) error
	// IsConversationOpen 对话是否有尚未退出的运行实例？
	IsConversationOpen(ctx context.Context, request *GetConversationRequest) (bool, error)
	// SetConversationExecutorSettings 更新完整 Executor 设置并返回记录；有 Session 在执行 Turn 时返回 session.ErrSessionBusy，新增未知 Executor 返回 conversation.ErrInvalidExecutorSettings。
	SetConversationExecutorSettings(ctx context.Context, request *SetConversationExecutorSettingsRequest) (defs.Conversation, error)
	// GetConversation 读取对话记录，对话没打开也能读；找不到时返回 ErrConversationNotFound。
	GetConversation(ctx context.Context, request *GetConversationRequest) (defs.Conversation, error)
	// ListConversations 分页读取匹配的对话及根 Session；Archived 为 true 只查已归档，否则只查未归档。
	ListConversations(ctx context.Context, request *dao.ListConversationsRequest) (storage.Page[dao.ConversationListEntry, dao.RecordCursor[defs.ConversationID]], error)
	// ListProjects 列出共享库的项目，来源只影响最近活跃时间。
	ListProjects(ctx context.Context, source string) ([]dao.Project, error)
	// CreateProject 解析工作目录，返回该位置已有或新建的项目。
	CreateProject(ctx context.Context, location defs.WorkLocation) (dao.Project, error)
	// SetProjectName 给已有项目改名。
	SetProjectName(ctx context.Context, location defs.WorkLocation, name string) error
	// DeleteProject 删除空项目。
	DeleteProject(ctx context.Context, location defs.WorkLocation) error
	// SetConversationTitle 保存标题的前 256 个字符，已打开对话的订阅者会收到标题变化。
	SetConversationTitle(ctx context.Context, request *SetConversationTitleRequest) error
	// ForkConversation 按截取点给目标 Agent 继承历史并打开分叉；Ephemeral 时分叉写进内存库、不进对话列表。
	ForkConversation(ctx context.Context, request *ForkConversationRequest) (defs.Conversation, error)
	// SetConversationArchived 更新归档时间并返回记录，状态相同时不写入；临时和未保存对话返回 ErrConversationNotFound。
	SetConversationArchived(ctx context.Context, request *SetConversationArchivedRequest) (defs.Conversation, error)
	// DeleteConversation 停止对话并删除全部记录和历史，删除成功后结束这个对话打开的终端；有 Session 在执行 Turn 时返回 session.ErrSessionBusy，临时和未保存对话返回 ErrConversationNotFound。
	DeleteConversation(ctx context.Context, request *DeleteConversationRequest) error
	// UploadAttachmentChunk 将一片写入指定 Executor 的附件目录，最后一片提交文件。
	UploadAttachmentChunk(ctx context.Context, request *UploadAttachmentChunkRequest) (*UploadAttachmentChunkResult, error)

	// SubmitInput 将输入交给已打开对话的目标 Session；普通新对话先保存，未指定目标时使用根 Session。
	SubmitInput(ctx context.Context, request *SubmitInputRequest) (defs.ItemID, error)
	// InterruptTurn 请求取消根 Session 的活动 Turn，不等待结束；没有活动 Turn 时返回空 TurnID。
	InterruptTurn(ctx context.Context, request *InterruptTurnRequest) (defs.TurnID, error)
	// SteerInput 将根 Session 的排队用户输入移入指定轮。
	SteerInput(ctx context.Context, request *SteerInputRequest) error
	// InterruptTurnWithInput 将排队用户输入置顶并取消指定轮。
	InterruptTurnWithInput(ctx context.Context, request *InterruptTurnWithInputRequest) error
	// WithdrawInput 原子取走根 Session 的完整待处理用户输入组。
	WithdrawInput(ctx context.Context, request *WithdrawInputRequest) ([]*defs.Item, error)
	// AppendContextItems 把 Item 交给已打开对话的根 Session，下一轮 Turn 开始时写在本轮输入之前，不启动 Turn；
	// Item 无效时返回错误，都不收；对话没打开时返回 ErrConversationNotOpen。
	AppendContextItems(ctx context.Context, request *AppendContextItemsRequest) (err error)
	// CompactContext 请求根 Session 启动压缩 Turn 并返回 TurnID；有活动 Turn 或排队输入时返回 session.ErrSessionBusy，普通新对话先保存。
	CompactContext(ctx context.Context, request *CompactContextRequest) (defs.TurnID, error)
	// SubscribeConversation 订阅已打开对话的标题与全部 Session 运行信息，先返回初始信息再有序推送变化，订阅上下文结束后退订。
	SubscribeConversation(ctx context.Context, request *SubscribeConversationRequest) (*ConversationSubscription, error)
	// SubscribeSession 订阅已打开对话中一个 Session 的内容，订阅上下文结束后退订。
	SubscribeSession(ctx context.Context, request *SubscribeSessionRequest) (*SessionSubscription, error)
	// SubscribeRunningConversations 返回当前运行集合并订阅变化，ctx 结束后退订。
	SubscribeRunningConversations(ctx context.Context) (subscription *RunningConversationsSubscription, err error)

	// GetSessionContextUsage 读取已打开对话中一个 Session 的上下文占用详情，取自最近的测量和模型调用记录。
	GetSessionContextUsage(ctx context.Context, request *GetSessionContextUsageRequest) (SessionContextUsage, error)
	// GetSessionDetails 读取已打开对话中的 Session 配置和最新标题。
	GetSessionDetails(ctx context.Context, request *GetSessionDetailsRequest) (conversation.SessionDetails, error)
	// GetMCPServers 返回已打开对话的执行环境及客户端 MCP 连接情况，不等待连接；未打开时返回 ErrConversationNotOpen。
	GetMCPServers(ctx context.Context, request *GetConversationRequest) ([]conversation.MCPServerInfo, error)
	// SetClientExecutor 登记已打开对话的客户端环境；Servers 为空时注销同一连接的登记。
	SetClientExecutor(ctx context.Context, request *SetClientExecutorRequest) error
	// ListModels 返回公开模型目录和指定 Agent 的默认模型，不含连接信息与凭证。
	ListModels(ctx context.Context, request *ListModelsRequest) (ModelList, error)
	// GetHooks 按配置顺序返回 Hook 信息，未配置时返回空切片。
	GetHooks(ctx context.Context) ([]*hook.HookInfo, error)
	// ListAgents 按配置顺序返回当前定义中的 Agent 名、说明和默认模型，不含系统指令。
	ListAgents(ctx context.Context) ([]AgentInfo, error)
	// ListExecutors 按 ExecutorProvider 给的顺序返回 Executor 说明和默认目录。
	ListExecutors(ctx context.Context) ([]conversation.ExecutorDetails, error)
	// ResolveWorkspaceDirectory 按当前 ExecutorProvider 解析工作目录；SSH Executor 每次调用建立连接，结束后断开。
	ResolveWorkspaceDirectory(ctx context.Context, request *ResolveWorkspaceDirectoryRequest) (string, error)
	// OpenTerminal 为选定的 Executor 新建独立工作区并启动 shell；工作区建好后 ctx 结束只取消等待，终端照常启动和登记。独立查询遇到未知 Executor 时返回 conversation.ErrInvalidExecutorSettings，
	// virtual Executor 返回 workspace.ErrTTYUnsupported，没结束的终端达到上限时返回 terminal.ErrTerminalLimitReached。
	OpenTerminal(ctx context.Context, request *OpenTerminalRequest) (opened *OpenedTerminal, err error)
	// GetTerminal 查找已打开的终端，已结束但记录还在的也返回；找不到时返回 terminal.ErrTerminalNotFound，不新建。
	GetTerminal(ctx context.Context, terminalID string) (result terminal.Terminal, err error)
	// GetConversationTerminal 读取实际登记在指定对话下的终端。
	GetConversationTerminal(ctx context.Context, conversationID defs.ConversationID, terminalID string) (terminal.Terminal, error)
	// SubscribeTerminals 返回运行中的终端并订阅变化，ctx 结束后退订。
	SubscribeTerminals(ctx context.Context) (subscription *TerminalsSubscription, err error)
	// GetWorkspaceDirectories 列出指定 Executor 上一个目录的普通直接子目录，请求结束后关闭临时工作区。
	GetWorkspaceDirectories(ctx context.Context, request *GetWorkspaceDirectoriesRequest) (directories *conversation.WorkspaceDirectories, err error)
	// SetDefinitions 替换整份定义，并行装配已打开对话；等待接收完成，结果列出等待空闲后自动应用的对话，单个装配失败只记日志。
	SetDefinitions(ctx context.Context, request *Definitions) (SetDefinitionsResult, error)
	// PublishDefinitions 发布 Runtime 定义，返回尚待装配的对话。
	PublishDefinitions(ctx context.Context, request *Definitions) (*PublishedDefinitions, error)
	// GetSkills 返回指定范围的 Skill 目录；IncludeDisabled 为 true 时列出禁用项，禁用标记取自最新定义。
	GetSkills(ctx context.Context, request *GetSkillsRequest) ([]skill.SkillInfo, error)
	// GetSkill 从同一目录读取指定 Skill 的正文。
	GetSkill(ctx context.Context, request *GetSkillsRequest, name, file string) (string, error)
	// SetSessionModel 保存已打开对话中 Session 的模型和推理强度，下个 Turn 起生效，返回记录并推送运行信息；已保存但通知 Session 失败时，仍推送运行信息并返回记录和错误。
	SetSessionModel(ctx context.Context, request *SetSessionModelRequest) (defs.Session, error)
	// SetSessionAgent 保留身份并切换空闲会话的执行者。
	SetSessionAgent(ctx context.Context, request *SetSessionAgentRequest) (defs.Session, error)

	// ListSessions 分页读取对话内的 Session 记录。
	ListSessions(ctx context.Context, request *dao.ListSessionsRequest) (storage.Page[defs.Session, dao.RecordCursor[defs.SessionID]], error)
	// GetSession 从对话自己的 DAO 读取会话记录。
	GetSession(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) (defs.Session, error)
	// IsSessionDescendant 目标是否是同一对话里来源 Session 的后代？
	IsSessionDescendant(ctx context.Context, conversationID defs.ConversationID, source, target defs.SessionID) (bool, error)
	// IsSessionRecordDescendant 已读的目标记录是否是同一对话里来源 Session 的后代？
	IsSessionRecordDescendant(ctx context.Context, source defs.SessionID, target defs.Session) (bool, error)
	// GetSessionByID 从共享库按 SessionID 读取记录（含所属 ConversationID）；未找到时返回 ErrSessionNotFound。
	GetSessionByID(ctx context.Context, request *GetSessionByIDRequest) (defs.Session, error)
	// ListTurns 按请求排序分页读取 Session 的 Turn，默认按 TurnID，也支持 UpdatedAt；不要求对话已打开。
	ListTurns(ctx context.Context, request *ListTurnsRequest) (storage.Page[defs.Turn, dao.RecordCursor[defs.TurnID]], error)
	// GetTurns 按请求顺序返回找到的 Turn，跳过不存在的记录，不要求对话已打开。
	GetTurns(ctx context.Context, request *GetTurnsRequest) ([]defs.Turn, error)
	// ListItems 分页读取对话内一个 Session 的日志。
	ListItems(ctx context.Context, request *ListItemsRequest) (storage.Page[dao.LoggedItem, storage.Ordinal], error)
}

// runtimeImpl 保存当前定义、运行中的对话表、没保存的对话存储和交给 Run 事件循环的请求通道。
type runtimeImpl struct {
	// opt 的 Definitions 只用来建初始的 definitions，构造后清空。
	opt RuntimeOpt
	// query、mutation 是用共用库的 Records、Logs 构造的 DAO，已保存的对话都用它。
	query    dao.Query
	mutation dao.Mutation
	// definitions 是当前的定义：只由 Run 的事件循环整份替换，读的地方每次调用取一次。
	definitions atomic.Pointer[runtimeDefinitions]

	// started 是 Run 只能调用一次的令牌。
	started chan struct{}
	// stopped 在 Run 返回前关闭。
	stopped chan struct{}
	// requests 是交给 Run 事件循环的请求。
	requests chan runtimeRequest

	// runningConversations 是运行中或正在退出的对话；只由 Run 的事件循环读写。
	runningConversations map[defs.ConversationID]*runtimeConversation
	// runningChanged 合并已打开对话运行状态变化的唤醒；对话循环只做非阻塞发送。
	runningChanged chan struct{}
	// runningSubscribers 是全局运行集合的订阅，只由 Runtime 事件循环读写。
	runningSubscribers map[*subscriptionStream[RunningConversations]]*runtimeSubscriber
	// openGroup 让同一个对话 ID 同时只在一个调用方 goroutine 里装配实例，同时打开的调用方共用它的结果。
	openGroup singleflight.Group
	// unsavedConversationStores 是活着的临时对话和还没保存的新对话各自的存储：建对话时存入；
	// 新对话 Persist 成功，或对话结束、被移出运行表时删除并关闭内存库。
	unsavedConversationStores syncmap.SyncMap[defs.ConversationID, *unsavedConversationStore]
	// attachmentUploadLocks 串行处理同一对话、同一上传 ID 的磁盘操作；提交后删除。
	attachmentUploadLocks syncmap.SyncMap[string, *sync.Mutex]
	// interactiveTerminals 是用户打开的 shell，Run 返回前停止并等待全部。
	interactiveTerminals terminal.TerminalManager
	envdConnections      envdlink.EnvdConnections
	// terminalConversations 是 Runtime 已登记的终端：编号到打开它的对话，没有对话时值为空。
	terminalConversations syncmap.SyncMap[string, defs.ConversationID]
	// terminalsChanged 合并终端打开和结束的唤醒，容量 1。
	terminalsChanged chan struct{}
	// terminalSubscribers 是运行中终端的订阅，只由 Runtime 事件循环读写。
	terminalSubscribers map[*subscriptionStream[[]RunningTerminal]]*runtimeSubscriber
	// tasks 是各对话的运行任务、交互终端管理器、启动终端和结束对话终端的任务，只在 Run 的事件循环内启动，Run 返回前等待。
	tasks sync.WaitGroup
}

// RuntimeOpt 保存全部对话共享的依赖，构造后只读。
type RuntimeOpt struct {
	EnvdConnections envdlink.EnvdConnections
	ServerURL       string
	// DataDirectory 是本机保存对话数据及附件的根目录。
	DataDirectory string
	// SessionTokenSecret 是签发会话 Token 使用的 serve 令牌。
	SessionTokenSecret *sessiontoken.Secret
	// ModelClient 是全部对话共用的模型客户端，须支持并发调用；nil 时每个对话创建默认客户端。
	ModelClient llmkit.Client
	// Records、Logs 是共用库的记录和日志存储；Runtime 用它们建共用的 DAO，也用作新对话暂存记录的目标。
	Records storage.RecordStorage
	Logs    storage.LogStorage
	// ProjectLogs 是共享 DAO 使用的项目日志存储。
	ProjectLogs storage.LogStorage
	// Definitions 是初始的整份定义：Agent 至少一个，每个 Session 按持久化的 AgentName 选择；各 Agent 的默认模型和摘要模型
	// 引用模型目录里的项，模型目录为空时不能新建对话，等 SetDefinitions 加上模型；MCP server 只给至少一个 Agent 会用到的建连接。
	Definitions *Definitions
	// Telemetry 是遥测管道，由 Run 挂到 ctx 供全部对话使用；nil 时使用全局兜底。
	Telemetry *telemetry.Telemetry
	// UnsavedConversationIdleTimeout 是没保存的对话（临时对话、还没收到第一条输入的新对话）没有订阅者、也没有 Session 在跑后，
	// 等多久结束并丢弃，不受后台命令影响；NewRuntimeOpt 默认 60 秒。
	UnsavedConversationIdleTimeout time.Duration
	// SavedConversationIdleTimeout 是已保存的对话没有订阅者、也没有 Session 或后台命令在跑后，等多久停止运行实例；
	// 记录不动，下次 OpenConversation 重新装配。NewRuntimeOpt 默认 0，表示不停止。
	SavedConversationIdleTimeout time.Duration
	// MaxImageBytes 是 read_file 交给模型的单张图片上限，来自 tools.max_image_kb；serve 启动时定，reload 不变。
	// NewRuntimeOpt 默认 500 KiB。
	MaxImageBytes int
}

// NewRuntimeOpt 设置共享存储、初始定义和默认运行配置。
func NewRuntimeOpt(records storage.RecordStorage, logs, projectLogs storage.LogStorage, definitions *Definitions) *RuntimeOpt {
	// 1. 填入共享依赖，未保存对话的空闲时长设为 60 秒，单图上限设为 500 KiB。
	return &RuntimeOpt{
		Records:                        records,
		Logs:                           logs,
		ProjectLogs:                    projectLogs,
		Definitions:                    definitions,
		UnsavedConversationIdleTimeout: 60 * time.Second,
		MaxImageBytes:                  500 << 10,
	}
}

// WithModelClient 设置全部对话使用的模型客户端。
func (opt *RuntimeOpt) WithModelClient(client llmkit.Client) *RuntimeOpt {
	// 1. 保存客户端并返回配置。
	opt.ModelClient = client
	return opt
}

// WithUnsavedConversationIdleTimeout 修改未保存对话的空闲丢弃时长。
func (opt *RuntimeOpt) WithUnsavedConversationIdleTimeout(timeout time.Duration) *RuntimeOpt {
	// 1. 保存空闲时长并返回同一份配置。
	opt.UnsavedConversationIdleTimeout = timeout
	return opt
}

// WithSavedConversationIdleTimeout 修改已保存对话的空闲停止时长。
func (opt *RuntimeOpt) WithSavedConversationIdleTimeout(timeout time.Duration) *RuntimeOpt {
	// 1. 保存空闲时长并返回同一份配置。
	opt.SavedConversationIdleTimeout = timeout
	return opt
}

// NewRuntime 校验依赖，创建共享 DAO 并保存初始定义。
func NewRuntime(opt *RuntimeOpt) (Runtime, error) {
	// 1. 检查存储和至少一个 Agent 定义，未保存对话的空闲时长必须为正数，已保存对话的不能为负。
	if opt == nil || opt.Records == nil || opt.Logs == nil || opt.Definitions == nil || len(opt.Definitions.Agents) == 0 {
		return nil, errors.New("runtime requires record storage, log storage and at least one agent")
	}
	if opt.UnsavedConversationIdleTimeout <= 0 {
		return nil, errors.New("runtime requires a positive unsaved conversation idle timeout")
	}
	if opt.SavedConversationIdleTimeout < 0 {
		return nil, errors.New("runtime requires a non-negative saved conversation idle timeout")
	}
	// 2. 创建共享 DAO。
	query, mutation, err := dao.NewDAO(dao.NewDAOOpt(opt.Records, opt.Logs, opt.ProjectLogs))
	if err != nil {
		return nil, fmt.Errorf("create runtime DAO: %w", err)
	}
	// 3. 创建交互终端管理器，终端结束时唤醒 Runtime 重新发布终端列表。
	terminalsChanged := make(chan struct{}, 1)
	interactiveTerminals, err := terminal.NewTerminalManager(terminal.NewTerminalManagerOpt().WithTerminalFinished(terminalsChanged))
	if err != nil {
		return nil, fmt.Errorf("create interactive terminal manager: %w", err)
	}
	// 4. 初始化请求通道和运行表，保存初始定义后清掉 opt 里的定义；模型目录可以为空。
	connections := opt.EnvdConnections
	if connections == nil {
		connections = envdlink.NewEnvdConnections()
	}
	connections.SetEnvdConnections(opt.Definitions.EnvdConfigs)
	r := &runtimeImpl{
		envdConnections:      connections,
		opt:                  *opt,
		query:                query,
		mutation:             mutation,
		started:              make(chan struct{}, 1),
		stopped:              make(chan struct{}),
		requests:             make(chan runtimeRequest),
		runningConversations: make(map[defs.ConversationID]*runtimeConversation),
		runningChanged:       make(chan struct{}, 1),
		runningSubscribers:   make(map[*subscriptionStream[RunningConversations]]*runtimeSubscriber),
		interactiveTerminals: interactiveTerminals,
		terminalsChanged:     terminalsChanged,
		terminalSubscribers:  make(map[*subscriptionStream[[]RunningTerminal]]*runtimeSubscriber),
	}
	r.definitions.Store(newRuntimeDefinitions(opt.Definitions))
	r.opt.Definitions = nil
	r.opt.EnvdConnections = nil
	return r, nil
}

// Run 运行 Runtime 事件循环：串行处理运行表、定义和终端登记的变更，ctx 结束后等全部对话和终端退出再返回。
func (r *runtimeImpl) Run(ctx context.Context) error {
	// 1. 拒绝重复运行，登记退出通知和遥测。
	select {
	case r.started <- struct{}{}:
	default:
		return errors.New("Runtime Run can only be called once")
	}
	defer close(r.stopped)
	ctx = telemetry.ContextWithTelemetry(ctx, r.opt.Telemetry)
	// 2. 启动交互终端管理器，ctx 结束时它停止并等待全部终端。
	r.tasks.Go(func() { _ = r.interactiveTerminals.Run(ctx) })
	r.tasks.Go(func() { _ = r.envdConnections.Run(ctx) })
	// 3. 分发查找、启动、停止、记录修改、定义替换、终端打开和订阅请求。
	for {
		select {
		case request := <-r.requests:
			switch request := request.(type) {
			case *runningConversationRequested:
				r.handleRunningConversationRequested(request)
			case *conversationStartRequested:
				r.handleConversationStartRequested(ctx, request)
			case *conversationStopped:
				r.handleConversationStopped(ctx, request)
			case *conversationTitleChangeRequested:
				r.handleConversationTitleChangeRequested(request)
			case *conversationArchiveChangeRequested:
				r.handleConversationArchiveChangeRequested(request)
			case *conversationDeleteRequested:
				r.handleConversationDeleteRequested(ctx, request)
			case *conversationCloseRequested:
				r.handleConversationCloseRequested(ctx, request)
			case *runningConversationsRequested:
				r.handleRunningConversationsRequested(request)
			case *optionsProbeRequested:
				r.handleOptionsProbeRequested(ctx, request)
			case *definitionsChangeRequested:
				r.handleDefinitionsChangeRequested(request)
			case *runningSubscribeRequested:
				r.handleRunningSubscribeRequested(ctx, request)
			case *runningUnsubscribeRequested:
				removeSubscriber(r.runningSubscribers, request.stream, request.reason)
			case *terminalOpenRequested:
				r.handleTerminalOpenRequested(request)
			case *terminalsSubscribeRequested:
				r.handleTerminalsSubscribeRequested(request)
			case *terminalsUnsubscribeRequested:
				removeSubscriber(r.terminalSubscribers, request.stream, request.reason)
			default:
				panic(fmt.Sprintf("unsupported Runtime request %T", request))
			}
		case <-r.runningChanged:
			r.publishRunningConversations(ctx)
		case <-r.terminalsChanged:
			r.publishRunningTerminals()
		case <-r.envdConnections.GetOnlineChanges():
			// 机器上线后只重新装配曾略过 Skill 的对话，不阻塞 Runtime 事件循环。
			for _, running := range r.runningConversations {
				if !running.isStopped() {
					r.tasks.Go(func() {
						if err := running.conversation.RefreshRecoveredSkills(ctx, r.definitions.Load().conversationDefinitions); err != nil && ctx.Err() == nil {
							telemetry.GetLogger(ctx).Warn("refresh executor skills failed", "conversation_id", running.conversation.GetID(), "error", err)
						}
					})
				}
			}
		case <-ctx.Done():
			// 4. 上下文结束后等待全部对话、终端和后台任务退出，关闭仍登记的内存库，再返回上下文错误。
			for stream := range r.runningSubscribers {
				removeSubscriber(r.runningSubscribers, stream, ErrRuntimeStopped)
			}
			for stream := range r.terminalSubscribers {
				removeSubscriber(r.terminalSubscribers, stream, ErrRuntimeStopped)
			}
			r.tasks.Wait()
			for _, conversationID := range r.unsavedConversationStores.Keys() {
				r.discardUnsavedConversationStore(ctx, conversationID)
			}
			return ctx.Err()
		}
	}
}

// CreateConversation 创建并启动新对话。
func (r *runtimeImpl) CreateConversation(ctx context.Context, request *CreateConversationRequest) (defs.Conversation, error) {
	// 1. 解析外部模型引用。
	definitions := r.definitions.Load().conversationDefinitions
	resolved := resolveCreateModel(*request, definitions.Agents)
	// 2. 创建对话，已保存的 Executor 设置传零值。
	return r.createConversation(ctx, &resolved, defs.ExecutorSettings{}, definitions)
}

// createConversation 选择存储、装配并启动新对话。
func (r *runtimeImpl) createConversation(ctx context.Context, request *CreateConversationRequest, storedSettings defs.ExecutorSettings, definitions *conversation.ConversationDefinitions) (defs.Conversation, error) {
	// 1. 原生历史摘要写入共享库，临时对话及待保存对话使用内存库。
	isExternal := slices.ContainsFunc(definitions.Agents, func(agentDef *agent.AgentDefinition) bool {
		return agentDef.Name == request.AgentName && agentDef.Type.IsExternal()
	})
	query, mutation := r.query, r.mutation
	var store *unsavedConversationStore
	if request.Ephemeral || isExternal || request.forkSummary == "" {
		var err error
		store, err = r.openUnsavedConversationStore(request.Ephemeral)
		if err != nil {
			return defs.Conversation{}, err
		}
		query, mutation = store.query, store.mutation
	}
	// 2. 按目标 Agent、模型和 Executor 设置装配对话。
	opt := &conversation.ConversationOpt{
		DetachedConversations: r.query,
		SessionTokenSecret:    r.opt.SessionTokenSecret,
		ServerURL:             r.opt.ServerURL,
		DataDirectory:         r.opt.DataDirectory,
		InitialOptions:        request.InitialOptions,
		Ephemeral:             request.Ephemeral,
		ForkSummary:           request.forkSummary,
		ForkedFromID:          request.forkedFromID,
		Source:                request.Source,
		ModelClient:           r.opt.ModelClient,
		Query:                 query,
		Mutation:              mutation,
		Definitions:           definitions,
		Environment:           request.Environment,
		MaxImageBytes:         r.opt.MaxImageBytes,
		WithoutExecutors:      request.WithoutExecutors,
	}
	instance, err := conversation.CreateConversation(ctx, cmp.Or(request.ConversationID, defs.NewConversationID()), request.AgentName, request.Model, request.ExecutorSettings, storedSettings, opt)
	if err != nil {
		if store != nil {
			err = errors.Join(err, store.database.Close())
		}
		return defs.Conversation{}, err
	}
	// 3. 启动对话；外部根会话等待首次绑定。
	var rootCreated chan error
	if isExternal {
		rootCreated = make(chan error, 1)
	}
	result := r.startConversation(ctx, instance, store, nil, rootCreated)
	if result.err != nil {
		if store != nil {
			result.err = errors.Join(result.err, store.database.Close())
		}
		return defs.Conversation{}, result.err
	}
	if rootCreated != nil {
		select {
		case err = <-rootCreated:
		case <-ctx.Done():
			result.runningConversation.cancel()
			err = <-rootCreated
		}
		if err != nil {
			result.runningConversation.cancel()
			<-result.runningConversation.stopped
			if r.unsavedConversationStores.DeleteIf(result.record.ID, func(registered *unsavedConversationStore) bool { return registered == store }) {
				err = errors.Join(err, store.database.Close())
			}
			return defs.Conversation{}, err
		}
	}
	return result.record, nil
}

// OpenConversation 返回已打开对话的记录，或装配并启动已有对话。
func (r *runtimeImpl) OpenConversation(ctx context.Context, request *OpenConversationRequest) (defs.Conversation, error) {
	running, err := r.getOrOpenConversation(ctx, request)
	if err != nil {
		return defs.Conversation{}, err
	}
	return running.getRecord(ctx)
}

// getOrOpenConversation 让冷开订阅、历史读取和显式打开共用同一次装配，返回登记的实例。
func (r *runtimeImpl) getOrOpenConversation(ctx context.Context, request *OpenConversationRequest) (*runtimeConversation, error) {
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if !errors.Is(err, ErrConversationNotOpen) {
		return running, err
	}
	opened, err, _ := r.openGroup.Do(string(request.ConversationID), func() (any, error) {
		record, err := r.GetConversation(ctx, &GetConversationRequest{ConversationID: request.ConversationID})
		if err != nil {
			return nil, err
		}
		result := r.openConversation(ctx, record, record.ExecutorSettings, request.Environment, false)
		if errors.Is(result.err, errConversationAlreadyOpen) {
			return result.runningConversation, nil
		}
		return result.runningConversation, result.err
	})
	if err != nil {
		return nil, err
	}
	return opened.(*runtimeConversation), nil
}

// IsConversationOpen 对话是否有尚未退出的运行实例？
func (r *runtimeImpl) IsConversationOpen(ctx context.Context, request *GetConversationRequest) (bool, error) {
	// 1. 查找运行实例，将未打开错误转换为 false。
	_, err := r.getRunningConversation(ctx, request.ConversationID)
	if errors.Is(err, ErrConversationNotOpen) {
		return false, nil
	}
	return err == nil, err
}

// SetConversationExecutorSettings 更新运行对话的 Executor 设置，或按新设置打开已有对话。
func (r *runtimeImpl) SetConversationExecutorSettings(ctx context.Context, request *SetConversationExecutorSettingsRequest) (defs.Conversation, error) {
	// 1. 循环查找运行实例；装配期间被别人打开时重新查找。
	for {
		running, err := r.getRunningConversation(ctx, request.ConversationID)
		// 2. 已打开时：有 Session 在执行 Turn 返回 session.ErrSessionBusy；否则让对话原地换上新设置，再读取最新记录。
		if err == nil {
			if running.isAnySessionRunning(ctx) {
				return defs.Conversation{}, session.ErrSessionBusy
			}
			previous := running.conversation.GetExecutorSettings().GetConversationWorkLocation()
			if _, err := running.conversation.SetExecutorSettings(ctx, request.ExecutorSettings); err != nil {
				return defs.Conversation{}, err
			}
			record, err := running.getRecord(ctx)
			location := record.ExecutorSettings.GetConversationWorkLocation()
			if err != nil || running.isUnsaved() || previous == location || location.Directory == "" {
				return record, err
			}
			// 原地重配置有可能已换运行设置但写库失败，只有已写入共享库的位置才建项目。
			saved, found, err := r.query.GetConversation(ctx, record.ID)
			if err != nil || !found || saved.ArchivedAt != 0 || saved.ExecutorSettings.GetConversationWorkLocation() != location {
				return record, err
			}
			_, err = r.mutation.GetOrCreateProject(ctx, location)
			return record, err
		}
		if !errors.Is(err, ErrConversationNotOpen) {
			return defs.Conversation{}, err
		}
		// 3. 未打开时保留原设置用来校验，按新设置装配，登记时写入补齐 local 目录的设置。
		record, err := r.GetConversation(ctx, &GetConversationRequest{ConversationID: request.ConversationID})
		if err != nil {
			return defs.Conversation{}, err
		}
		storedSettings := record.ExecutorSettings
		record.ExecutorSettings = request.ExecutorSettings
		result := r.openConversation(ctx, record, storedSettings, nil, true)
		if errors.Is(result.err, errConversationAlreadyOpen) {
			continue
		}
		if result.err != nil {
			return result.record, result.err
		}
		location := result.record.ExecutorSettings.GetConversationWorkLocation()
		if result.record.ArchivedAt == 0 && storedSettings.GetConversationWorkLocation() != location {
			_, err = r.mutation.GetOrCreateProject(ctx, location)
		}
		return result.record, err
	}
}

// ListProjects 列出共享库的项目，来源只影响最近活跃时间。
func (r *runtimeImpl) ListProjects(ctx context.Context, source string) ([]dao.Project, error) {
	// 1. 查询共享库的项目和最近活跃时间。
	return r.query.ListProjects(ctx, source)
}

// CreateProject 解析 Executor 的目录并返回该位置的项目。
func (r *runtimeImpl) CreateProject(ctx context.Context, location defs.WorkLocation) (dao.Project, error) {
	// 1. 使用工作区共用规则解析并校验目录。
	directory, err := r.ResolveWorkspaceDirectory(ctx, &ResolveWorkspaceDirectoryRequest{
		ExecutorID: location.ExecutorID,
		Directory:  location.Directory,
	})
	if err != nil {
		return dao.Project{}, err
	}
	// 2. 以解析后的工作位置读取或创建项目。
	location.Directory = directory
	return r.mutation.GetOrCreateProject(ctx, location)
}

// SetProjectName 给已有项目改名。
func (r *runtimeImpl) SetProjectName(ctx context.Context, location defs.WorkLocation, name string) error {
	// 1. 保存新名字。
	return r.mutation.SetProjectName(ctx, location, name)
}

// DeleteProject 删除空项目。
func (r *runtimeImpl) DeleteProject(ctx context.Context, location defs.WorkLocation) error {
	// 1. 检查项目对话后删除项目。
	return r.mutation.DeleteProject(ctx, location)
}

// SetClientExecutor 将客户端环境登记转发给已打开的对话。
func (r *runtimeImpl) SetClientExecutor(ctx context.Context, request *SetClientExecutorRequest) error {
	// 1. 校验登记所需的标识，取得运行中的对话。
	if request == nil || request.ConversationID == "" || request.ConnectionID == "" || request.ExecutorID == "" {
		return fmt.Errorf("%w: set client executor requires a conversation ID, a connection ID and an executor ID", conversation.ErrInvalidExecutorSettings)
	}
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return err
	}
	// 2. 交给对话更新登记。
	return running.conversation.SetClientExecutor(ctx, conversation.ClientExecutorRegistration{
		ConnectionID: request.ConnectionID,
		ExecutorID:   request.ExecutorID,
		Description:  request.Description,
		Servers:      request.Servers,
	})
}

// GetConversation 读取对话记录。
func (r *runtimeImpl) GetConversation(ctx context.Context, request *GetConversationRequest) (defs.Conversation, error) {
	// 1. 从对话所用存储读取记录；不存在时返回 ErrConversationNotFound。
	query, _, _ := r.getConversationDAO(request.ConversationID)
	record, found, err := query.GetConversation(ctx, request.ConversationID)
	if err != nil {
		return defs.Conversation{}, err
	}
	if !found {
		return defs.Conversation{}, fmt.Errorf("%w: %s", ErrConversationNotFound, request.ConversationID)
	}
	// 2. 截取标题并返回记录。
	record.Title = defs.TruncateConversationTitle(record.Title)
	return record, nil
}

// ListConversations 返回一页对话和根 Session 记录。
func (r *runtimeImpl) ListConversations(
	ctx context.Context,
	request *dao.ListConversationsRequest,
) (storage.Page[dao.ConversationListEntry, dao.RecordCursor[defs.ConversationID]], error) {
	// 1. 从共享库查询匹配的对话。
	page, err := r.query.ListConversations(ctx, *request)
	if err != nil {
		return page, err
	}
	// 2. 截取各条标题并返回分页结果。
	for index := range page.Items {
		page.Items[index].Conversation.Title = defs.TruncateConversationTitle(page.Items[index].Conversation.Title)
	}
	return page, nil
}

// SetConversationTitle 经 Runtime 事件循环保存对话标题。
func (r *runtimeImpl) SetConversationTitle(ctx context.Context, request *SetConversationTitleRequest) error {
	// 1. 提交改名请求；Runtime 停止或上下文结束时返回对应错误。
	change := &conversationTitleChangeRequested{
		ctx:     ctx,
		request: request,
		reply:   make(chan error, 1),
	}
	select {
	case r.requests <- change:
	case <-r.stopped:
		return ErrRuntimeStopped
	case <-ctx.Done():
		return ctx.Err()
	}
	// 2. 等待保存结果。
	return <-change.reply
}

// SubmitInput 保存新对话，把输入交给指定 Session，用户输入时给空标题自动命名。
func (r *runtimeImpl) SubmitInput(ctx context.Context, request *SubmitInputRequest) (defs.ItemID, error) {
	// 1. 取得运行实例，并将尚未保存的新对话写进共享库；写入失败时不转交输入。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return "", err
	}
	if _, err := r.saveConversation(ctx, request.ConversationID); err != nil {
		return "", err
	}
	// 2. 先保存下一轮的模型选择，再把输入交给目标 Session。
	if request.Model != "" || request.ReasoningEffort != "" {
		selection := defs.ModelSelection{ReasoningEffort: request.ReasoningEffort}
		if request.Model != "" {
			selection.Ref, err = defs.ParseModelRef(request.Model)
			if err != nil {
				return "", err
			}
		}
		id := cmp.Or(request.SessionID, running.conversation.GetRootSessionID())
		if selection.Ref.ModelID == "default" {
			record, err := r.GetSession(ctx, request.ConversationID, id)
			if err != nil {
				return "", err
			}
			if record.External != nil && record.External.AgentType == defs.AgentTypeACP && selection.Ref.ProviderID == record.AgentName {
				selection.Ref = defs.ModelRef{}
			}
		}
		if selection != (defs.ModelSelection{}) {
			if _, err := running.setSessionModel(ctx, id, selection); err != nil {
				return "", err
			}
		}
	}
	itemID, err := running.conversation.HandleInput(ctx, &conversation.ConversationInput{
		SessionID: request.SessionID,
		Mode:      request.Mode,
		From:      request.From,
		Content:   request.Content,
		InputID:   request.InputID,
	})
	if err != nil {
		return "", err
	}
	// 3. 用户输入接收后，标题为空时用正文开头命名；请求取消也照样保存，失败只记日志。
	if request.From.Kind == defs.IdentityUser {
		if title := getTitleFromInput(request.Content); title != "" {
			titleCtx := context.WithoutCancel(ctx)
			if err := running.setTitle(titleCtx, title, true); err != nil {
				telemetry.GetLogger(ctx).Warn("save automatic conversation title failed", "error", err)
			}
		}
	}
	return itemID, nil
}

// InterruptTurn 请求中断已打开对话根 Session 的活动 Turn。
func (r *runtimeImpl) InterruptTurn(ctx context.Context, request *InterruptTurnRequest) (defs.TurnID, error) {
	// 1. 取得运行实例。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return "", err
	}
	// 2. 请求中断，不等待 Turn 结束。
	return running.conversation.InterruptTurn(ctx)
}

// CompactContext 保存新对话并请求根 Session 启动压缩 Turn。
func (r *runtimeImpl) CompactContext(ctx context.Context, request *CompactContextRequest) (defs.TurnID, error) {
	// 1. 取得运行实例。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return "", err
	}
	// 2. 写入尚未保存的新对话，失败时不启动压缩。
	if _, err := r.saveConversation(ctx, request.ConversationID); err != nil {
		return "", err
	}
	// 3. 请求压缩并返回 TurnID，不等待压缩结束。
	return running.conversation.CompactContext(ctx)
}

// SubscribeRunningConversations 经 Runtime 事件循环登记全局运行集合订阅。
func (r *runtimeImpl) SubscribeRunningConversations(ctx context.Context) (*RunningConversationsSubscription, error) {
	// 1. 提交订阅上下文，Runtime 停止或请求取消时返回错误。
	request := &runningSubscribeRequested{ctx: ctx, reply: make(chan runningSubscribeReply, 1)}
	select {
	case r.requests <- request:
	case <-r.stopped:
		return nil, ErrRuntimeStopped
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// 2. 返回初始集合及之后的事件流。
	reply := <-request.reply
	return reply.subscription, reply.err
}

// handleRunningSubscribeRequested 登记运行订阅并读取初始集合。
func (r *runtimeImpl) handleRunningSubscribeRequested(ctx context.Context, request *runningSubscribeRequested) {
	// 1. 登记订阅和取消监听；取消请求交回 Runtime 事件循环处理。
	stream := &subscriptionStream[RunningConversations]{events: make(chan RunningConversations, subscriptionBufferSize)}
	r.runningSubscribers[stream] = &runtimeSubscriber{
		stopWatching: context.AfterFunc(request.ctx, func() {
			select {
			case r.requests <- &runningUnsubscribeRequested{stream: stream, reason: context.Cause(request.ctx)}:
			case <-r.stopped:
			}
		}),
	}
	// 2. 初始读取同时响应 Runtime 和订阅方取消；失败时撤销登记并回复错误。
	readCtx, cancel := context.WithCancel(request.ctx)
	stopWatchingRuntime := context.AfterFunc(ctx, cancel)
	initial, err := r.getRunningConversations(readCtx)
	stopWatchingRuntime()
	cancel()
	if ctx.Err() != nil {
		err = ErrRuntimeStopped
	}
	if err != nil {
		removeSubscriber(r.runningSubscribers, stream, err)
		request.reply <- runningSubscribeReply{err: err}
		return
	}
	// 3. 返回当前完整集合，留在唤醒通道中的变化由后续循环重新读取。
	request.reply <- runningSubscribeReply{subscription: &RunningConversationsSubscription{
		Initial: initial, Events: stream.events, stream: stream,
	}}
}

// getRunningConversations 读取已打开对话中正在执行 Turn 的完整 ID 集合。
func (r *runtimeImpl) getRunningConversations(ctx context.Context) (RunningConversations, error) {
	// 1. 逐个询问已打开实例；已经退出的对话不属于运行集合。
	result := RunningConversations{ConversationIDs: make([]defs.ConversationID, 0)}
	for conversationID, running := range r.runningConversations {
		if !running.isStopped() && running.isAnySessionRunning(ctx) {
			result.ConversationIDs = append(result.ConversationIDs, conversationID)
		}
		if err := ctx.Err(); err != nil {
			return RunningConversations{}, err
		}
	}
	// 2. 取消不返回部分或假空集合，成功时按 ID 排序。
	if err := ctx.Err(); err != nil {
		return RunningConversations{}, err
	}
	slices.Sort(result.ConversationIDs)
	return result, nil
}

// publishRunningConversations 重新读取完整运行集合并发送给已登记的订阅者。
func (r *runtimeImpl) publishRunningConversations(ctx context.Context) {
	// 1. 没有订阅者时不读取；读取失败时关闭全部流。
	if len(r.runningSubscribers) == 0 {
		return
	}
	running, err := r.getRunningConversations(ctx)
	if err != nil {
		if ctx.Err() != nil {
			err = ErrRuntimeStopped
		}
		for stream := range r.runningSubscribers {
			removeSubscriber(r.runningSubscribers, stream, err)
		}
		return
	}
	// 2. 入队完整集合，缓冲已满的订阅以 ErrSubscriberTooSlow 关闭。
	for stream := range r.runningSubscribers {
		select {
		case stream.events <- running:
		default:
			removeSubscriber(r.runningSubscribers, stream, ErrSubscriberTooSlow)
		}
	}
}

// signalChanged 非阻塞唤醒 Runtime 重新读取并发布运行集合或终端列表。
func signalChanged(changed chan<- struct{}) {
	// 1. 通道已有未处理的唤醒时合并本次唤醒。
	select {
	case changed <- struct{}{}:
	default:
	}
}

// SubscribeConversation 登记已打开对话的标题和 Session 运行信息订阅。
func (r *runtimeImpl) SubscribeConversation(ctx context.Context, request *SubscribeConversationRequest) (*ConversationSubscription, error) {
	// 1. 取得运行实例。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return nil, err
	}
	// 2. 登记对话订阅并取得同一时刻的初始信息。
	reply, err := running.subscribe(ctx, "")
	if err != nil {
		return nil, err
	}
	// 3. 返回标题、Session 信息和后续事件通道。
	return &ConversationSubscription{
		Title:    reply.title,
		Sessions: reply.sessions,
		Events:   reply.statusStream.events,
		stream:   reply.statusStream,
	}, nil
}

// handleConversationTitleChangeRequested 按对话是否已打开，交给对话保存标题或直接写库。
func (r *runtimeImpl) handleConversationTitleChangeRequested(change *conversationTitleChangeRequested) {
	// 1. 已打开时让对话事件循环保存标题并回复。
	request, ctx := change.request, change.ctx
	if running := r.runningConversations[request.ConversationID]; running != nil && !running.isStopped() {
		change.reply <- running.setTitle(ctx, request.Title, false)
		return
	}
	// 2. 其余对话读取记录、截取新标题后写回，回复保存结果。
	_, mutation, _ := r.getConversationDAO(request.ConversationID)
	record, err := r.GetConversation(ctx, &GetConversationRequest{ConversationID: request.ConversationID})
	if err == nil {
		record.Title = defs.TruncateConversationTitle(request.Title)
		err = mutation.SetConversation(ctx, record)
	}
	change.reply <- err
}

// ForkConversation 按指定轮次为目标 Agent 继承已保存的历史并打开分叉。
func (r *runtimeImpl) ForkConversation(ctx context.Context, request *ForkConversationRequest) (defs.Conversation, error) {
	// 1. 读取已保存的来源对话和选中的 Session。
	sourceConversation, err := r.getSavedConversation(ctx, request.ConversationID)
	if err != nil {
		return defs.Conversation{}, err
	}
	sourceSession, err := r.GetSession(ctx, sourceConversation.ID, cmp.Or(request.SourceSessionID, sourceConversation.RootSessionID))
	if err != nil {
		return defs.Conversation{}, err
	}

	// 2. 解析目标 Agent、模型和初始选项，临时分叉按目标定义检查。
	runtimeDefs := r.definitions.Load()
	definitions := runtimeDefs.conversationDefinitions
	createRequest := CreateConversationRequest{
		AgentName:        request.AgentName,
		Model:            request.Model,
		InitialOptions:   request.InitialOptions,
		ConversationID:   request.ForkedConversationID,
		ExecutorSettings: request.ExecutorSettings,
		Environment:      request.Environment,
		Ephemeral:        request.Ephemeral,
		forkedFromID:     sourceConversation.ID,
	}
	if request.AgentName == "" || request.AgentName == request.Model.Ref.ProviderID {
		createRequest = resolveCreateModel(createRequest, definitions.Agents)
	}
	_, isNativeModel := runtimeDefs.modelsByRef[createRequest.Model.Ref]
	var usesDefaultAgent, inheritsSourceAgent bool
	switch {
	case createRequest.AgentName != "":
	case sourceSession.External != nil && isNativeModel:
		createRequest.AgentName = runtimeDefs.defaultAgentName
		usesDefaultAgent = true
	default:
		createRequest.AgentName = sourceSession.AgentName
		inheritsSourceAgent = true
	}
	index := slices.IndexFunc(definitions.Agents, func(agentDef *agent.AgentDefinition) bool {
		return agentDef.Name == createRequest.AgentName
	})
	if index < 0 {
		return defs.Conversation{}, fmt.Errorf("unknown agent %q", createRequest.AgentName)
	}
	targetAgentDef := definitions.Agents[index]
	isTargetExternal := targetAgentDef.Type.IsExternal()
	if usesDefaultAgent && isTargetExternal {
		return defs.Conversation{}, fmt.Errorf("default agent %q is external, specify agent_name to select a native agent", targetAgentDef.Name)
	}
	if inheritsSourceAgent && sourceSession.External == nil && isTargetExternal {
		return defs.Conversation{}, fmt.Errorf("agent %s type changed from %s to %s", sourceSession.AgentName, defs.AgentTypeNative, targetAgentDef.Type)
	}
	if isTargetExternal && request.Ephemeral && len(targetAgentDef.ACP.EphemeralParamOverwrite) == 0 {
		return defs.Conversation{}, fmt.Errorf("agent %s does not support temporary sessions", targetAgentDef.Name)
	}
	if isTargetExternal && createRequest.Model.Ref != (defs.ModelRef{}) {
		return defs.Conversation{}, fmt.Errorf("model %s belongs to a different agent than %s", createRequest.Model.Ref, targetAgentDef.Name)
	}
	if !isTargetExternal && createRequest.Model == (defs.ModelSelection{}) && targetAgentDef.Name == sourceSession.AgentName {
		createRequest.Model = sourceSession.Model
	}

	// 3. 原生历史直接读对话库；外部历史打开来源并等待回放。跨后端或外部目标使用历史正文。
	sourceQuery := r.query
	if sourceSession.External != nil {
		running, err := r.getOrOpenConversation(ctx, &OpenConversationRequest{ConversationID: sourceConversation.ID})
		if err != nil {
			return defs.Conversation{}, err
		}
		sourceQuery, _, err = running.conversation.GetSessionHistoryDAO(ctx, sourceSession.ID, true)
		if err != nil {
			return defs.Conversation{}, err
		}
		if isTargetExternal && targetAgentDef.Name == sourceSession.AgentName && request.Model == (defs.ModelSelection{}) &&
			!slices.ContainsFunc(createRequest.InitialOptions, func(option defs.ExternalOptionSelection) bool { return option.Kind == "model" }) {
			options, _ := running.conversation.GetLiveExternalOptions(sourceSession.ID)
			if options.Model != nil && options.Model.CurrentValue != "" && options.Model.CurrentValue != "default" {
				createRequest.InitialOptions = append(slices.Clone(createRequest.InitialOptions), defs.ExternalOptionSelection{
					Kind:  "model",
					Value: options.Model.CurrentValue,
				})
			}
		}
	}

	// 4. 涉及外部 Agent 的分叉用历史正文创建，外部目标继承来源绑定的工作位置。
	if sourceSession.External != nil || isTargetExternal {
		createRequest.forkSummary, err = conversation.GetForkHistorySummary(ctx, sourceQuery, sourceSession, request.BeforeTurnID, request.LastTurnID)
		if err != nil && !errors.Is(err, conversation.ErrNothingToFork) {
			return defs.Conversation{}, err
		}
		if external := sourceSession.External; isTargetExternal && external != nil && createRequest.ExecutorSettings.DefaultExecutorID == "" {
			settings := &createRequest.ExecutorSettings
			settings.DefaultExecutorID = external.ExecutorID
			if settings.WorkspaceDirectories[external.ExecutorID] == "" {
				settings.WorkspaceDirectories = maps.Clone(settings.WorkspaceDirectories)
				if settings.WorkspaceDirectories == nil {
					settings.WorkspaceDirectories = make(map[string]string)
				}
				settings.WorkspaceDirectories[external.ExecutorID] = external.Cwd
			}
		}
		return r.createConversation(ctx, &createRequest, sourceConversation.ExecutorSettings, definitions)
	}

	// 5. 原生分叉复制 Item 和 Turn，临时分叉使用自己的内存库。
	target := &conversation.ConversationOpt{
		Ephemeral:             request.Ephemeral,
		DetachedConversations: r.query,
		SessionTokenSecret:    r.opt.SessionTokenSecret,
		ServerURL:             r.opt.ServerURL,
		DataDirectory:         r.opt.DataDirectory,
		ModelClient:           r.opt.ModelClient,
		Query:                 r.query,
		Mutation:              r.mutation,
		Definitions:           definitions,
		Environment:           request.Environment,
		MaxImageBytes:         r.opt.MaxImageBytes,
	}
	var store *unsavedConversationStore
	if request.Ephemeral {
		if store, err = r.openUnsavedConversationStore(true); err != nil {
			return defs.Conversation{}, err
		}
		target.Query, target.Mutation = store.query, store.mutation
	}

	forked, err := conversation.ForkConversation(ctx, &conversation.ForkConversationRequest{
		Source:               sourceConversation,
		SourceQuery:          sourceQuery,
		SourceSession:        sourceSession,
		ForkedConversationID: request.ForkedConversationID,
		BeforeTurnID:         request.BeforeTurnID,
		LastTurnID:           request.LastTurnID,
		AgentName:            targetAgentDef.Name,
		Model:                createRequest.Model,
		ExecutorSettings:     request.ExecutorSettings,
	}, target)
	if err != nil && store != nil {
		err = errors.Join(err, store.database.Close())
	}
	// 6. 截取点之前没有历史时创建未保存的对话。
	if errors.Is(err, conversation.ErrNothingToFork) {
		return r.createConversation(ctx, &createRequest, sourceConversation.ExecutorSettings, definitions)
	}
	if err != nil {
		return defs.Conversation{}, err
	}

	// 7. 装配并登记复制出的分叉，同时保存补齐后的 Executor 设置。
	if store != nil {
		instance, err := conversation.GetConversation(ctx, forked, sourceConversation.ExecutorSettings, target)
		if err != nil {
			return defs.Conversation{}, errors.Join(err, store.database.Close())
		}
		settings := instance.GetExecutorSettings()
		result := r.startConversation(ctx, instance, store, &settings, nil)
		if result.err != nil {
			return defs.Conversation{}, errors.Join(result.err, store.database.Close())
		}
		return result.record, nil
	}
	result := r.openConversation(ctx, forked, sourceConversation.ExecutorSettings, request.Environment, true)
	if errors.Is(result.err, errConversationAlreadyOpen) {
		result.record, result.err = result.runningConversation.getRecord(ctx)
		if result.err != nil {
			return defs.Conversation{}, result.err
		}
	}
	// 8. 其余打开错误时删除复制出的记录与历史，删除失败只记日志。
	if result.err != nil {
		if err := r.mutation.DeleteConversation(context.WithoutCancel(ctx), forked.ID); err != nil {
			telemetry.GetLogger(ctx).Warn("delete forked conversation failed", "error", err)
		}
		return defs.Conversation{}, result.err
	}
	// 9. 对话已保存；项目失败只向调用方报错，不清理分叉。
	_, err = r.mutation.GetOrCreateProject(ctx, result.record.ExecutorSettings.GetConversationWorkLocation())
	return result.record, err
}

// SetConversationArchived 经 Runtime 事件循环更新归档状态，返回对话记录。
func (r *runtimeImpl) SetConversationArchived(ctx context.Context, request *SetConversationArchivedRequest) (defs.Conversation, error) {
	// 1. 提交归档请求；Runtime 停止或上下文结束时返回对应错误。
	change := &conversationArchiveChangeRequested{
		ctx:     ctx,
		request: request,
		reply:   make(chan conversationReply, 1),
	}
	select {
	case r.requests <- change:
	case <-r.stopped:
		return defs.Conversation{}, ErrRuntimeStopped
	case <-ctx.Done():
		return defs.Conversation{}, ctx.Err()
	}
	// 2. 等待更新结果，截取标题后返回记录。
	result := <-change.reply
	if result.err != nil {
		return defs.Conversation{}, result.err
	}
	result.record.Title = defs.TruncateConversationTitle(result.record.Title)
	return result.record, nil
}

// handleConversationArchiveChangeRequested 更新已保存对话的归档状态。
func (r *runtimeImpl) handleConversationArchiveChangeRequested(change *conversationArchiveChangeRequested) {
	// 1. 从共享库读取记录；临时和未保存对话按不存在处理。
	request, ctx := change.request, change.ctx
	record, err := r.getSavedConversation(ctx, request.ConversationID)
	if err != nil {
		change.reply <- conversationReply{err: err}
		return
	}
	// 2. 已打开时交给对话事件循环保存；未打开时直接保存。
	wasArchived := record.ArchivedAt != 0
	if running := r.runningConversations[request.ConversationID]; running != nil && !running.isStopped() {
		record, err = running.setArchived(ctx, request.Archived)
	} else {
		record, err = saveConversationArchived(ctx, r.mutation, record, request.Archived)
	}
	// 3. 取消归档后补建项目，项目失败不回滚对话。
	if err == nil && wasArchived && record.ArchivedAt == 0 {
		_, err = r.mutation.GetOrCreateProject(ctx, record.ExecutorSettings.GetConversationWorkLocation())
	}
	change.reply <- conversationReply{
		record: record,
		err:    err,
	}
}

// saveConversationArchived 更新未打开对话的归档记录。
func saveConversationArchived(ctx context.Context, mutation dao.Mutation, record defs.Conversation, archived bool) (defs.Conversation, error) {
	// 1. 按传入的最新记录算出归档后的记录，状态相同时原样返回。
	record, isChanged := getArchivedConversation(record, archived)
	if !isChanged {
		return record, nil
	}
	// 2. 写入归档记录并返回，失败时包装对话 ID。
	if err := mutation.SetConversation(ctx, record); err != nil {
		return defs.Conversation{}, fmt.Errorf("set Conversation %s archived: %w", record.ID, err)
	}
	return record, nil
}

// CloseConversation 经 Runtime 事件循环关闭对话运行实例。
func (r *runtimeImpl) CloseConversation(ctx context.Context, request *CloseConversationRequest) error {
	// 1. 提交关闭请求，或返回 Runtime 停止及调用方取消错误。
	change := &conversationCloseRequested{request: request, reply: make(chan error, 1)}
	select {
	case r.requests <- change:
	case <-r.stopped:
		return ErrRuntimeStopped
	case <-ctx.Done():
		return ctx.Err()
	}
	// 2. 等待已接收的关闭操作完成。
	return <-change.reply
}

// handleConversationCloseRequested 检查待处理工作，停止空闲实例并移除运行记录。
func (r *runtimeImpl) handleConversationCloseRequested(ctx context.Context, request *conversationCloseRequested) {
	// 1. 未打开时直接成功；运行中的实例有待处理工作或查询失败时保持不变。
	running := r.runningConversations[request.request.ConversationID]
	if running == nil {
		request.reply <- nil
		return
	}
	if !running.isStopped() {
		busy, err := running.conversation.IsBusy(ctx)
		if err != nil {
			request.reply <- err
			return
		}
		if busy {
			request.reply <- session.ErrSessionBusy
			return
		}
		// 2. 取消并等待 Session、连接和工作区结束。
		running.cancel()
		<-running.stopped
	}
	// 3. 移除实例并丢弃未保存内存库；后续旧退出通知按实例身份跳过。
	r.handleConversationStopped(ctx, &conversationStopped{runningConversation: running})
	request.reply <- nil
}

// DeleteConversation 经 Runtime 事件循环删除已保存对话。
func (r *runtimeImpl) DeleteConversation(ctx context.Context, request *DeleteConversationRequest) error {
	// 1. 提交删除请求；Runtime 停止或上下文结束时返回对应错误。
	change := &conversationDeleteRequested{
		request: request,
		reply:   make(chan error, 1),
	}
	select {
	case r.requests <- change:
	case <-r.stopped:
		return ErrRuntimeStopped
	case <-ctx.Done():
		return ctx.Err()
	}
	// 2. 等待删除结果。
	return <-change.reply
}

// handleConversationDeleteRequested 删除空闲对话和它的历史。
func (r *runtimeImpl) handleConversationDeleteRequested(ctx context.Context, request *conversationDeleteRequested) {
	// 1. 确认对话已保存。
	conversationID := request.request.ConversationID
	if _, err := r.getSavedConversation(ctx, conversationID); err != nil {
		request.reply <- err
		return
	}
	// 2. 实例仍在运行时检查 Turn 和后台命令，忙时回复 session.ErrSessionBusy；否则取消并等待实例退出。
	if running := r.runningConversations[conversationID]; running != nil && !running.isStopped() {
		if running.isBusy(ctx) {
			request.reply <- session.ErrSessionBusy
			return
		}
		// 只等 stopped 关闭；运行任务随后发来的 conversationStopped 由之后的事件循环处理，移除实例。
		running.cancel()
		<-running.stopped
	}
	// 3. 删除记录和日志；删除成功后在 r.tasks 里结束终端并清理附件。
	err := r.mutation.DeleteConversation(ctx, conversationID)
	if err == nil {
		r.tasks.Go(func() { r.stopConversationTerminals(ctx, conversationID) })
		r.tasks.Go(func() { r.removeConversationAttachments(ctx, conversationID) })
	}
	request.reply <- err
}

// UploadAttachmentChunk 按磁盘上的位置续写附件，最后一片提交文件。
func (r *runtimeImpl) UploadAttachmentChunk(ctx context.Context, request *UploadAttachmentChunkRequest) (*UploadAttachmentChunkResult, error) {
	// 1. 校验上传标识、文件名和总大小，选定对话内可用的 Executor。
	uploadID, err := uuid.Parse(request.UploadID)
	if err != nil {
		return nil, errors.New("invalid attachment upload_id")
	}
	name := request.FileName
	if !filepath.IsLocal(name) || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return nil, errors.New("invalid attachment name")
	}
	if request.Offset < 0 {
		return nil, errors.New("invalid attachment offset")
	}
	if request.Offset > (10<<20)-int64(len(request.Data)) {
		return nil, errors.New("attachment exceeds 10 MB")
	}
	executorID := request.ExecutorID
	if executorID == "" {
		return nil, fmt.Errorf("%w: attachment upload requires executor_id", conversation.ErrInvalidExecutorSettings)
	}
	record, err := r.GetConversation(ctx, &GetConversationRequest{ConversationID: request.ConversationID})
	if err != nil {
		return nil, err
	}
	executors, err := r.definitions.Load().conversationDefinitions.Executors.GetExecutors(ctx, record.ID)
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(executors, func(listed executor.Executor) bool { return listed.GetDefinition().ID == executorID })
	if index < 0 || !record.ExecutorSettings.IsExecutorAvailable(executorID) {
		return nil, fmt.Errorf("%w: unavailable executor %q", conversation.ErrInvalidExecutorSettings, executorID)
	}
	// 2. 打开选定的 Workspace，串行检查和修改同一上传的文件。
	work, directory, err := r.openAttachmentWorkspace(ctx, executors[index], record.ID)
	if err != nil {
		return nil, err
	}
	defer work.Close()
	files, ok := work.(workspace.AppendableWorkspace)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	lockKey := string(record.ID) + "/" + uploadID.String()
	for {
		lock, _ := r.attachmentUploadLocks.LoadOrStore(lockKey, new(sync.Mutex))
		lock.Lock()
		// 提交后删除的旧锁不能继续处理在它上面等待的请求。
		if registered, _ := r.attachmentUploadLocks.Load(lockKey); registered == lock {
			defer lock.Unlock()
			break
		}
		lock.Unlock()
	}
	// 3. 已提交文件通过已有文件引用应答。
	filePath := workspace.GetWorkspaceAbsolutePath(work, directory, uploadID.String()+"/"+name)
	result := &UploadAttachmentChunkResult{}
	metadata, err := files.GetMetadata(ctx, filePath, false)
	if err == nil {
		if !metadata.IsFile {
			return nil, workspace.ErrNotRegularFile
		}
		result.ReceivedSize = metadata.Size
		if request.Final {
			result.Attachment = &defs.FileRef{Name: name, MIME: request.MimeType, Size: metadata.Size, Path: filePath}
			r.attachmentUploadLocks.Delete(lockKey)
		}
		return result, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// 4. 续写临时文件；偏移不符时只报告已有大小。
	partialPath := filePath + ".partial"
	size, matched, err := files.AppendFile(ctx, partialPath, request.Offset, request.Data)
	if err != nil {
		return nil, err
	}
	result.ReceivedSize = size
	if !request.Final || !matched {
		return result, nil
	}
	// 5. 最后一片写完后原地改名，返回完整文件引用。
	if err := files.RenameFile(ctx, partialPath, filePath); err != nil {
		return nil, err
	}
	result.Attachment = &defs.FileRef{Name: name, MIME: request.MimeType, Size: size, Path: filePath}
	r.attachmentUploadLocks.Delete(lockKey)
	return result, nil
}

// openAttachmentWorkspace 打开附件所在 Executor 的工作区并返回对话附件目录。
func (r *runtimeImpl) openAttachmentWorkspace(ctx context.Context, selected executor.Executor, conversationID defs.ConversationID) (workspace.Workspace, string, error) {
	// 1. 远端需先打开工作区，才能从目标机解析登录用户的附件目录。
	definition := selected.GetDefinition()
	var work workspace.Workspace
	var err error
	if definition.Kind == defs.ExecutorKindSSH || definition.Kind == defs.ExecutorKindEnvd {
		root := "/"
		if definition.Kind == defs.ExecutorKindEnvd {
			root = definition.WorkspaceDirectory
			if status, _ := executor.GetEnvdExecutorStatus(selected); status != defs.EnvdOnline {
				return nil, "", errors.New("envd attachment executor is offline")
			}
		}
		work, err = selected.NewWorkspace(ctx, &executor.NewWorkspaceRequest{RootDirectory: root})
		if err != nil {
			return nil, "", err
		}
	}
	directory, err := executor.GetConversationAttachmentDirectory(ctx, work, definition, r.opt.DataDirectory, conversationID)
	if err != nil {
		if work != nil {
			_ = work.Close()
		}
		return nil, "", err
	}
	if definition.Kind == defs.ExecutorKindEnvd {
		allowed, allowedDirectory := workspace.GetWorkspaceFileAccess(work)
		if !allowed || allowedDirectory != "" && !workspace.IsWorkspacePathWithin(work, allowedDirectory, directory) {
			_ = work.Close()
			return nil, "", os.ErrPermission
		}
		if allowedDirectory == "" {
			home, err := work.GetHomeDirectory(ctx)
			_ = work.Close()
			if err != nil {
				return nil, "", err
			}
			work, err = selected.NewWorkspace(ctx, &executor.NewWorkspaceRequest{RootDirectory: home})
			if err != nil {
				return nil, "", err
			}
		}
	}
	// 2. 本机在确认数据目录和 Executor 支持附件后打开。
	if work == nil {
		work, err = selected.NewWorkspace(ctx, &executor.NewWorkspaceRequest{RootDirectory: r.opt.DataDirectory})
		if err != nil {
			return nil, "", err
		}
	}
	return work, directory, nil
}

// removeConversationAttachments 清理对话在本机和已配置的远端 Executor 上的附件目录。
func (r *runtimeImpl) removeConversationAttachments(ctx context.Context, conversationID defs.ConversationID) {
	// 1. 清理本机附件，并读取该对话的 Executor 列表。
	logger := telemetry.GetLogger(defs.ContextWithSessionCtxMeta(ctx, defs.SessionCtxMeta{ConversationID: conversationID}))
	if filepath.IsAbs(r.opt.DataDirectory) {
		if err := os.RemoveAll(filepath.Join(r.opt.DataDirectory, "attachments", string(conversationID))); err != nil {
			logger.Warn("remove local attachments failed", "error", err)
		}
	}
	executors, err := r.definitions.Load().conversationDefinitions.Executors.GetExecutors(ctx, conversationID)
	if err != nil {
		logger.Warn("list attachment executors failed", "error", err)
		return
	}
	// 2. 通过远端 Workspace 清理各远端目录，记录失败后继续。
	for _, selected := range executors {
		definition := selected.GetDefinition()
		if definition.Kind != defs.ExecutorKindSSH && definition.Kind != defs.ExecutorKindEnvd {
			continue
		}
		work, directory, err := r.openAttachmentWorkspace(ctx, selected, conversationID)
		if err == nil {
			err = errors.Join(removeAttachmentDirectory(ctx, work, directory), work.Close())
		}
		if err != nil {
			logger.Warn("remove remote attachments failed", "executor", definition.ID, "error", err)
		}
	}
}

// removeAttachmentDirectory 删除附件目录中的文件和子目录。
func removeAttachmentDirectory(ctx context.Context, work workspace.Workspace, directory string) error {
	// 1. 依次清理目录项，再删除目录。
	entries, err := work.ReadDirectory(ctx, directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := workspace.GetWorkspaceAbsolutePath(work, directory, entry.Name)
		if entry.IsDirectory {
			err = removeAttachmentDirectory(ctx, work, path)
		} else {
			err = work.Remove(ctx, path)
		}
		if err != nil {
			return err
		}
	}
	return work.Remove(ctx, directory)
}

// SubscribeSession 登记已打开对话中一个 Session 的内容订阅。
func (r *runtimeImpl) SubscribeSession(ctx context.Context, request *SubscribeSessionRequest) (*SessionSubscription, error) {
	// 1. 确认 Session 属于对话并取得运行实例。
	record, err := r.GetSession(ctx, request.ConversationID, request.SessionID)
	if err != nil {
		return nil, err
	}
	running, err := r.getOrOpenConversation(ctx, &OpenConversationRequest{ConversationID: record.ConversationID})
	if err != nil {
		return nil, err
	}
	if _, _, err = running.conversation.GetSessionHistoryDAO(ctx, record.ID, false); err != nil {
		return nil, err
	}
	// 2. 登记订阅，取得日志续传位置和生成中 Item。
	reply, err := running.subscribe(ctx, request.SessionID)
	if err != nil {
		return nil, err
	}
	// 3. 返回初始信息和后续事件通道。
	return &SessionSubscription{
		Restoring:        reply.restoring,
		ExternalState:    reply.externalState,
		HistorySource:    reply.historySource,
		LastSavedOrdinal: reply.lastSavedOrdinal,
		StreamingItems:   reply.streamingItems,
		PendingInputs:    reply.pendingInputs,
		Events:           reply.contentStream.events,
		stream:           reply.contentStream,
	}, nil
}

// GetSessionContextUsage 读取已打开对话中一个 Session 的上下文占用。
func (r *runtimeImpl) GetSessionContextUsage(ctx context.Context, request *GetSessionContextUsageRequest) (SessionContextUsage, error) {
	// 1. 取得运行实例。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return SessionContextUsage{}, err
	}
	// 2. 请求对话事件循环读取占用信息并返回结果。
	reply := make(chan contextUsageReply, 1)
	if err := running.sendRequest(ctx, &contextUsageRequested{
		sessionID: request.SessionID,
		reply:     reply,
	}); err != nil {
		return SessionContextUsage{}, err
	}
	result := <-reply
	return result.usage, result.err
}

// GetSessionDetails 读取 Session 的完整配置。
func (r *runtimeImpl) GetSessionDetails(ctx context.Context, request *GetSessionDetailsRequest) (conversation.SessionDetails, error) {
	// 1. 取得运行实例并读取 Session 配置。
	running, err := r.getSessionConversation(ctx, request.ConversationID, request.SessionID)
	if err != nil {
		return conversation.SessionDetails{}, err
	}
	details, err := running.conversation.GetSessionDetails(ctx, request.SessionID)
	if err != nil {
		return conversation.SessionDetails{}, err
	}
	// 2. 读取对话事件循环里的最新记录，填入标题。
	record, err := running.getRecord(ctx)
	if err != nil {
		return conversation.SessionDetails{}, err
	}
	details.Title = record.Title
	return details, nil
}

// GetMCPServers 读取已打开对话的 MCP 连接情况。
func (r *runtimeImpl) GetMCPServers(ctx context.Context, request *GetConversationRequest) ([]conversation.MCPServerInfo, error) {
	// 1. 取得运行实例。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return nil, err
	}
	// 2. 返回当前连接情况，不等待连接：环境按对话内顺序、环境内按 server ID 排列。
	return running.conversation.GetMCPServers(), nil
}

// GetSkills 返回调用范围内的 Skill，按名称或说明搜索。
func (r *runtimeImpl) GetSkills(ctx context.Context, request *GetSkillsRequest) ([]skill.SkillInfo, error) {
	// 1. 读取请求范围的目录。
	catalog, release, err := r.getSkillCatalog(ctx, request, request.IncludeDisabled)
	if err != nil {
		return nil, err
	}
	defer release()
	// 2. 按名称和说明搜索。
	query := strings.ToLower(strings.TrimSpace(request.Query))
	infos := slices.DeleteFunc(newSkillInfos(catalog), func(info skill.SkillInfo) bool {
		return !strings.Contains(strings.ToLower(info.Name), query) &&
			!strings.Contains(strings.ToLower(info.Description), query)
	})
	// 3. 全量目录按最新定义标记禁用项。
	if request.IncludeDisabled {
		disabledSkillNames := r.definitions.Load().conversationDefinitions.DisabledSkillNames
		for index := range infos {
			infos[index].Disabled = slices.Contains(disabledSkillNames, infos[index].Name)
		}
	}
	return infos, nil
}

// GetSkill 读取目录中指定 Skill 的文件，默认读取正文。
func (r *runtimeImpl) GetSkill(ctx context.Context, request *GetSkillsRequest, name, file string) (string, error) {
	// 1. 读取请求范围的启用目录。
	catalog, release, err := r.getSkillCatalog(ctx, request, false)
	if err != nil {
		return "", err
	}
	defer release()
	// 2. 在目录中按名称选择并读取正文。
	for _, listed := range catalog {
		if listed.Name == name {
			return listed.GetFileContent(ctx, file)
		}
	}
	return "", fmt.Errorf("skill %q is not available", name)
}

// getSkillCatalog 按对话会话、草稿 Agent 或内置范围装配目录。
func (r *runtimeImpl) getSkillCatalog(ctx context.Context, request *GetSkillsRequest, includeDisabled bool) ([]*skill.Skill, func(), error) {
	// 1. 已有对话使用目标 Session 已应用的目录。
	release := func() {}
	if request.ConversationID != "" {
		if request.SourceSessionID != "" {
			instance, err := r.GetCollaborationConversation(ctx, request.ConversationID)
			if err != nil {
				return nil, nil, err
			}
			catalog, err := instance.GetSessionSkills(request.SourceSessionID, includeDisabled)
			return catalog, release, err
		}
		running, err := r.getRunningConversation(ctx, request.ConversationID)
		if err != nil {
			return nil, nil, err
		}
		catalog, err := running.conversation.GetSessionSkills("", includeDisabled)
		return catalog, release, err
	}
	// 2. 未指定对话和 Agent 时只查询内置项。
	definitions := r.definitions.Load().conversationDefinitions
	if request.AgentName == "" {
		catalog, err := skill.WithBuiltinSkill(nil, definitions.DisabledSkillNames, includeDisabled)
		return catalog, release, err
	}
	// 3. 草稿按工作位置和 Agent 白名单选择目录。
	index := slices.IndexFunc(definitions.Agents, func(definition *agent.AgentDefinition) bool { return definition.Name == request.AgentName })
	if index < 0 {
		return nil, nil, fmt.Errorf("agent %q is not configured", request.AgentName)
	}
	catalog, release, err := conversation.LoadDraftSkills(ctx, request.ExecutorSettings, definitions)
	if err != nil {
		return nil, nil, err
	}
	selected := skill.GetSkillsByNames(definitions.Agents[index].SkillNames, catalog, includeDisabled)
	selected, err = skill.WithBuiltinSkill(selected, definitions.DisabledSkillNames, includeDisabled)
	if err != nil {
		release()
		return nil, nil, err
	}
	return selected, release, nil
}

// GetHooks 返回当前配置中的 Hook 说明。
func (r *runtimeImpl) GetHooks(_ context.Context) ([]*hook.HookInfo, error) {
	// 1. 读取当前定义并取出 Hook 信息。
	return hook.GetHookInfos(r.definitions.Load().conversationDefinitions.Hooks), nil
}

// ListAgents 按定义顺序返回 Agent 的公开说明。
func (r *runtimeImpl) ListAgents(context.Context) ([]AgentInfo, error) {
	// 1. 从当前定义提取 Agent 展示字段。
	return newAgentInfos(r.definitions.Load().conversationDefinitions.Agents), nil
}

// ListExecutors 按 ExecutorProvider 给的顺序返回 Executor 说明和默认工作目录。
func (r *runtimeImpl) ListExecutors(ctx context.Context) ([]conversation.ExecutorDetails, error) {
	// 1. 向 ExecutorProvider 要没有对话时的列表，提取展示字段。
	executors, err := r.definitions.Load().conversationDefinitions.Executors.GetExecutors(ctx, "")
	if err != nil {
		return nil, err
	}
	return newExecutorDetails(executors), nil
}

// ResolveWorkspaceDirectory 使用当前 ExecutorProvider 解析用户输入的工作目录。
func (r *runtimeImpl) ResolveWorkspaceDirectory(ctx context.Context, request *ResolveWorkspaceDirectoryRequest) (string, error) {
	// 1. 向 ExecutorProvider 要没有对话时的列表，交给对话目录解析方法。
	executors, err := r.definitions.Load().conversationDefinitions.Executors.GetExecutors(ctx, "")
	if err != nil {
		return "", err
	}
	return conversation.ResolveWorkspaceDirectory(ctx, executors, request.ExecutorID, request.Directory, request.BaseDirectory)
}

// OpenTerminal 为终端建立独立工作区，经事件循环启动 shell 并登记所属对话，返回已启动的终端。
func (r *runtimeImpl) OpenTerminal(ctx context.Context, request *OpenTerminalRequest) (*OpenedTerminal, error) {
	// 1. 校验 Executor 并建立工作区，这一步随 ctx 取消。
	terminalRequest, err := r.newTerminalRequest(ctx, request)
	if err != nil {
		return nil, err
	}
	// 2. 提交启动请求；事件循环收下前 ctx 结束或 Runtime 停止时，关闭工作区后返回，收下之后工作区归 pkg/terminal 关闭。
	open := &terminalOpenRequested{
		ctx:            ctx,
		request:        terminalRequest,
		conversationID: request.ConversationID,
		reply:          make(chan terminalOpenReply, 1),
	}
	select {
	case r.requests <- open:
	case <-r.stopped:
		terminalRequest.CloseWorkspace(ctx)
		return nil, ErrRuntimeStopped
	case <-ctx.Done():
		terminalRequest.CloseWorkspace(ctx)
		return nil, ctx.Err()
	}
	// 3. 等待启动和登记结果；ctx 先结束时只返回 ctx 错误，启动和登记照常完成。
	select {
	case reply := <-open.reply:
		return reply.opened, reply.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// newTerminalRequest 选择 Executor，为终端打开独占的工作区，返回启动 shell 要的完整请求。
func (r *runtimeImpl) newTerminalRequest(ctx context.Context, request *OpenTerminalRequest) (*terminal.TerminalRequest, error) {
	// 1. ExecutorID 为空时用 local；会话调用按所属对话已装配的执行环境选 Executor。
	executorID := cmp.Or(request.ExecutorID, defs.LocalExecutorID)
	var selected executor.Executor
	if request.UseConversationExecutor {
		instance, err := r.GetCollaborationConversation(ctx, request.ConversationID)
		if err != nil {
			return nil, err
		}
		selected, err = instance.GetExecutor(executorID)
		if err != nil {
			return nil, err
		}
	} else {
		executors, err := r.definitions.Load().conversationDefinitions.Executors.GetExecutors(ctx, request.ConversationID)
		if err != nil {
			return nil, err
		}
		index := slices.IndexFunc(executors, func(listed executor.Executor) bool { return listed.GetDefinition().ID == executorID })
		if index < 0 {
			return nil, fmt.Errorf("%w: unknown executor %q", conversation.ErrInvalidExecutorSettings, executorID)
		}
		selected = executors[index]
	}
	definition := selected.GetDefinition()
	if definition.Kind == defs.ExecutorKindMemory {
		return nil, fmt.Errorf("%w: memory executor has no workspace directory", conversation.ErrInvalidExecutorSettings)
	}
	if !definition.IsCapable(defs.ExecutorCapabilityTerminal) {
		if definition.DisableLocalExec {
			return nil, errors.New("local process execution is disabled on this device")
		}
		return nil, workspace.ErrTTYUnsupported
	}
	// 2. 目录为空时用默认工作目录，否则在临时工作区上解析并检查它是目录。
	directory := definition.WorkspaceDirectory
	if request.Directory != "" {
		resolved, err := conversation.ResolveWorkspaceDirectory(ctx, []executor.Executor{selected}, executorID, request.Directory, "")
		if err != nil {
			return nil, err
		}
		directory = resolved
	}
	// 3. 以起始目录为根打开这个终端独占的工作区。
	terminalWorkspace, err := selected.NewWorkspace(ctx, &executor.NewWorkspaceRequest{
		RootDirectory:      directory,
		Environment:        request.Environment,
		BrowserSessionName: request.ConversationID.GetBrowserSessionName(),
	})
	if err != nil {
		return nil, err
	}
	return &terminal.TerminalRequest{
		EnvironmentID: executorID,
		Workspace:     terminalWorkspace,
		Directory:     directory,
		Interactive:   true,
		Rows:          request.Rows,
		Cols:          request.Cols,
		OwnsWorkspace: true,
	}, nil
}

// handleTerminalOpenRequested 在 r.tasks 里启动 shell，登记所属对话并唤醒订阅；对话已删除时返回 ErrConversationNotFound。
func (r *runtimeImpl) handleTerminalOpenRequested(request *terminalOpenRequested) {
	r.tasks.Go(func() {
		// 1. 启动 shell，终端不随调用方的 ctx 取消；启动失败时工作区已由 pkg/terminal 关闭。
		started, err := r.interactiveTerminals.StartTerminal(context.WithoutCancel(request.ctx), request.request)
		if err != nil {
			request.reply <- terminalOpenReply{err: err}
			return
		}
		// 2. 先登记所属对话，再查一次对话。删除先删记录、再收集已登记的终端；
		// 两边总有一方能看到这个终端。查到对话已删除时，关掉刚启动的终端。
		r.terminalConversations.Store(started.GetInfo().ID, request.conversationID)
		if request.conversationID != "" {
			ctx := context.WithoutCancel(request.ctx)
			_, err := r.GetConversation(ctx, &GetConversationRequest{ConversationID: request.conversationID})
			if errors.Is(err, ErrConversationNotFound) {
				r.stopConversationTerminals(ctx, request.conversationID)
				request.reply <- terminalOpenReply{err: err}
				return
			}
		}
		// 3. 清掉已淘汰终端的记录，再唤醒订阅发布新列表。
		for _, terminalID := range r.terminalConversations.Keys() {
			if _, err := r.interactiveTerminals.GetTerminalByID(terminalID); err != nil {
				r.terminalConversations.Delete(terminalID)
			}
		}
		signalChanged(r.terminalsChanged)
		// 4. 回复已启动的终端、实际使用的 Executor 和起始目录。
		request.reply <- terminalOpenReply{opened: &OpenedTerminal{
			Terminal:   started,
			ExecutorID: request.request.EnvironmentID,
			Directory:  request.request.Directory,
		}}
	})
}

// GetTerminal 按编号查找已打开的终端。
func (r *runtimeImpl) GetTerminal(_ context.Context, terminalID string) (terminal.Terminal, error) {
	// 1. 在交互终端里查，找不到时返回 terminal.ErrTerminalNotFound。
	return r.interactiveTerminals.GetTerminalByID(terminalID)
}

// GetConversationTerminal 检查终端实际所属对话后返回终端。
func (r *runtimeImpl) GetConversationTerminal(ctx context.Context, conversationID defs.ConversationID, terminalID string) (terminal.Terminal, error) {
	if registered, found := r.terminalConversations.Load(terminalID); !found || registered != conversationID {
		return nil, errors.New("permission denied")
	}
	return r.GetTerminal(ctx, terminalID)
}

// SubscribeTerminals 经 Runtime 事件循环登记运行中终端的订阅。
func (r *runtimeImpl) SubscribeTerminals(ctx context.Context) (*TerminalsSubscription, error) {
	// 1. 提交订阅上下文，Runtime 停止或请求取消时返回错误。
	request := &terminalsSubscribeRequested{ctx: ctx, reply: make(chan *TerminalsSubscription, 1)}
	select {
	case r.requests <- request:
	case <-r.stopped:
		return nil, ErrRuntimeStopped
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// 2. 返回初始列表及之后的事件流。
	return <-request.reply, nil
}

// handleTerminalsSubscribeRequested 登记运行中终端的订阅并读取初始列表。
func (r *runtimeImpl) handleTerminalsSubscribeRequested(request *terminalsSubscribeRequested) {
	// 1. 登记订阅和取消监听；取消请求交回 Runtime 事件循环处理。
	stream := &subscriptionStream[[]RunningTerminal]{events: make(chan []RunningTerminal, subscriptionBufferSize)}
	r.terminalSubscribers[stream] = &runtimeSubscriber{
		stopWatching: context.AfterFunc(request.ctx, func() {
			select {
			case r.requests <- &terminalsUnsubscribeRequested{stream: stream, reason: context.Cause(request.ctx)}:
			case <-r.stopped:
			}
		}),
	}
	// 2. 返回当前完整列表，留在唤醒通道中的变化由后续循环重新发布。
	request.reply <- &TerminalsSubscription{
		Initial: r.getRunningTerminals(),
		Events:  stream.events,
		stream:  stream,
	}
}

// getRunningTerminals 按启动先后读取已登记且仍在运行的终端。
func (r *runtimeImpl) getRunningTerminals() []RunningTerminal {
	// 1. 只取 terminalConversations 里已登记、状态为 running 的终端，带上打开它的对话。
	startedTerminals := r.interactiveTerminals.ListAllTerminals()
	running := make([]RunningTerminal, 0, len(startedTerminals))
	for _, startedTerminal := range startedTerminals {
		info := startedTerminal.GetInfo()
		conversationID, registered := r.terminalConversations.Load(info.ID)
		if registered && (info.Status == terminal.TerminalStatusRunning || info.Status == terminal.TerminalStatusDisconnected) {
			running = append(running, RunningTerminal{Info: info, ConversationID: conversationID})
		}
	}
	return running
}

// publishRunningTerminals 重新读取完整列表并发送给已登记的订阅者。
func (r *runtimeImpl) publishRunningTerminals() {
	// 1. 没有订阅者时不读取。
	if len(r.terminalSubscribers) == 0 {
		return
	}
	// 2. 入队完整列表，缓冲已满的订阅以 ErrSubscriberTooSlow 关闭。
	running := r.getRunningTerminals()
	for stream := range r.terminalSubscribers {
		select {
		case stream.events <- running:
		default:
			removeSubscriber(r.terminalSubscribers, stream, ErrSubscriberTooSlow)
		}
	}
}

// stopConversationTerminals 结束一个对话打开的全部终端，每个最多等 terminalStopTimeout；失败只记 Warn。
func (r *runtimeImpl) stopConversationTerminals(ctx context.Context, conversationID defs.ConversationID) {
	// 1. 取出这个对话登记的终端编号。
	var terminalIDs []string
	r.terminalConversations.Range(func(terminalID string, terminalConversationID defs.ConversationID) bool {
		if terminalConversationID == conversationID {
			terminalIDs = append(terminalIDs, terminalID)
		}
		return true
	})
	// 2. 逐个限时结束；已被淘汰的终端跳过。
	for _, terminalID := range terminalIDs {
		conversationTerminal, err := r.interactiveTerminals.GetTerminalByID(terminalID)
		if err != nil {
			continue
		}
		stopCtx, cancel := context.WithTimeout(ctx, terminalStopTimeout)
		_, err = conversationTerminal.Stop(stopCtx)
		cancel()
		if err != nil {
			logCtx := defs.ContextWithSessionCtxMeta(ctx, defs.SessionCtxMeta{ConversationID: conversationID})
			telemetry.GetLogger(logCtx).Warn("stop conversation terminal failed", "terminal.id", terminalID, "error", err)
		}
	}
}

// GetWorkspaceDirectories 使用当前 ExecutorProvider 查询工作区目录候选。
func (r *runtimeImpl) GetWorkspaceDirectories(ctx context.Context, request *GetWorkspaceDirectoriesRequest) (*conversation.WorkspaceDirectories, error) {
	// 1. 向 ExecutorProvider 要没有对话时的列表，在本次临时工作区上列出目录。
	executors, err := r.definitions.Load().conversationDefinitions.Executors.GetExecutors(ctx, "")
	if err != nil {
		return nil, err
	}
	return conversation.GetWorkspaceDirectories(ctx, executors, request.ExecutorID, request.Directory, request.BaseDirectory)
}

// SetDefinitions 替换 Runtime 定义，并行装配已打开对话，返回等待空闲后应用的对话。
func (r *runtimeImpl) SetDefinitions(ctx context.Context, request *Definitions) (SetDefinitionsResult, error) {
	published, err := r.PublishDefinitions(ctx, request)
	if err != nil {
		return SetDefinitionsResult{}, err
	}
	return published.Apply(ctx), nil
}

// PublishDefinitions 发布定义，不等待对话装配。
func (r *runtimeImpl) PublishDefinitions(ctx context.Context, request *Definitions) (*PublishedDefinitions, error) {
	// 1. 检查至少有一个 Agent，整理新定义。
	if len(request.Agents) == 0 {
		return nil, errors.New("runtime requires at least one agent")
	}
	definitions := newRuntimeDefinitions(request)
	// 2. 经 Runtime 事件循环替换定义并取出运行对话。
	change := &definitionsChangeRequested{
		envdConfigs: request.EnvdConfigs,
		definitions: definitions,
		reply:       make(chan []*runtimeConversation, 1),
	}
	select {
	case r.requests <- change:
	case <-r.stopped:
		return nil, ErrRuntimeStopped
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &PublishedDefinitions{runtime: r, definitions: definitions, conversations: <-change.reply}, nil
}

// Apply 将已发布的定义交给等待装配的对话。
func (p *PublishedDefinitions) Apply(ctx context.Context) SetDefinitionsResult {
	if p == nil {
		return SetDefinitionsResult{}
	}

	// 3. 按对话 ID 排序；跳过已退出对话，并行装配并接收新配置，失败只记日志。
	runningConversations := p.conversations
	slices.SortFunc(runningConversations, func(a, b *runtimeConversation) int {
		return cmp.Compare(a.conversation.GetID(), b.conversation.GetID())
	})
	var result SetDefinitionsResult
	pending := make([]bool, len(runningConversations))
	var tasks sync.WaitGroup
	for index, running := range runningConversations {
		if running.isStopped() {
			continue
		}
		conversationID := running.conversation.GetID()
		tasks.Go(func() {
			if p.runtime.definitions.Load() != p.definitions {
				return
			}
			isPending, err := running.conversation.SetDefinitions(ctx, p.definitions.conversationDefinitions)
			if err != nil {
				logCtx := defs.ContextWithSessionCtxMeta(ctx, defs.SessionCtxMeta{ConversationID: conversationID})
				telemetry.GetLogger(logCtx).Warn("set conversation definitions failed", "error", err)
				return
			}
			pending[index] = isPending
		})
	}
	// 4. 等待全部接收完成，按对话 ID 收集等待应用的对话。
	tasks.Wait()
	for index, isPending := range pending {
		if isPending {
			result.PendingConversationIDs = append(result.PendingConversationIDs, runningConversations[index].conversation.GetID())
		}
	}
	return result
}

// SetSessionModel 保存 Session 所选模型并更新运行信息。
func (r *runtimeImpl) SetSessionModel(ctx context.Context, request *SetSessionModelRequest) (defs.Session, error) {
	// 1. 取得运行实例并保存所选模型。
	running, err := r.getSessionConversation(ctx, request.ConversationID, request.SessionID)
	if err != nil {
		return defs.Session{}, err
	}
	return running.setSessionModel(ctx, request.SessionID, request.Model)
}

// setSessionModel 保存选模并同步运行信息，让选模请求和提交输入使用相同路径。
func (running *runtimeConversation) setSessionModel(ctx context.Context, id defs.SessionID, selection defs.ModelSelection) (defs.Session, error) {
	// 1. 保存目标 Session 的模型，没保存成功时直接返回错误。
	record, err := running.conversation.SetSessionModel(ctx, id, selection)
	if record.ID == "" || record.External != nil {
		return record, err
	}
	// 2. 记录已保存：请求对话更新 Session 运行信息，对话已经退出时忽略；通知 Session 失败的错误随记录一起返回。
	_ = running.sendRequest(ctx, &sessionRecordReplaceRequested{record: record})
	return record, err
}

// ListSessions 返回对话内的一页 Session 记录。
func (r *runtimeImpl) ListSessions(
	ctx context.Context,
	request *dao.ListSessionsRequest,
) (storage.Page[defs.Session, dao.RecordCursor[defs.SessionID]], error) {
	// 1. 选择对话存储并查询一页记录。
	query, _, _ := r.getConversationDAO(request.ConversationID)
	return query.ListSessions(ctx, *request)
}

// IsSessionDescendant 目标是否是同一对话里来源 Session 的后代？
func (r *runtimeImpl) IsSessionDescendant(ctx context.Context, conversationID defs.ConversationID, source, target defs.SessionID) (bool, error) {
	// 1. 读取目标记录，再检查它的父链。
	record, err := r.GetSession(ctx, conversationID, target)
	if errors.Is(err, ErrSessionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return r.IsSessionRecordDescendant(ctx, source, record)
}

// IsSessionRecordDescendant 已读的目标记录是否是同一对话里来源 Session 的后代？
func (r *runtimeImpl) IsSessionRecordDescendant(ctx context.Context, source defs.SessionID, target defs.Session) (bool, error) {
	// 1. 从目标的父 Session 开始查询对话自己的 DAO。
	conversationID := target.ConversationID
	query, _, _ := r.getConversationDAO(conversationID)
	return conversation.IsSessionDescendant(source, target, func(id defs.SessionID) (defs.Session, bool, error) {
		return query.GetSession(ctx, conversationID, id)
	})
}

// GetSessionByID 从共享库按 SessionID 读取记录；普通新对话的 Session 要等对话保存后才查得到，临时对话的 Session 查不到。
func (r *runtimeImpl) GetSessionByID(ctx context.Context, request *GetSessionByIDRequest) (defs.Session, error) {
	// 1. 查询共享库；未找到时返回 ErrSessionNotFound。
	record, found, err := r.query.GetSessionByID(ctx, request.SessionID)
	if err != nil {
		return defs.Session{}, err
	}
	if !found {
		return defs.Session{}, fmt.Errorf("%w: %s", ErrSessionNotFound, request.SessionID)
	}
	return record, nil
}

// ListTurns 按请求排序和游标分页返回一个 Session 的 Turn 记录。
func (r *runtimeImpl) ListTurns(
	ctx context.Context,
	request *ListTurnsRequest,
) (storage.Page[defs.Turn, dao.RecordCursor[defs.TurnID]], error) {
	// 1. 检查请求包含对话 ID。
	if request.ConversationID == "" {
		return storage.Page[defs.Turn, dao.RecordCursor[defs.TurnID]]{}, errors.New("list Turns requires a conversation ID")
	}
	// 2. 选择对话存储并按请求排序和游标查询。
	query, err := r.getSessionDAO(ctx, request.ConversationID, request.SessionID)
	if err != nil {
		return storage.Page[defs.Turn, dao.RecordCursor[defs.TurnID]]{}, err
	}
	return query.ListTurns(ctx, dao.ListTurnsRequest{
		SessionID: request.SessionID,
		Order:     request.Order,
		Cursor:    request.Cursor,
		Limit:     request.Limit,
	})
}

// GetTurns 按请求顺序返回找到的 Turn 记录。
func (r *runtimeImpl) GetTurns(ctx context.Context, request *GetTurnsRequest) ([]defs.Turn, error) {
	// 1. 检查请求包含对话 ID。
	if request.ConversationID == "" {
		return nil, errors.New("get Turns requires a conversation ID")
	}
	// 2. 选择对话存储并批量查询，跳过不存在的 Turn。
	query, err := r.getSessionDAO(ctx, request.ConversationID, request.SessionID)
	if err != nil {
		return nil, err
	}
	return query.GetTurns(ctx, request.SessionID, request.TurnIDs)
}

// ListItems 分页读取对话内一个 Session 的日志。
func (r *runtimeImpl) ListItems(ctx context.Context, request *ListItemsRequest) (storage.Page[dao.LoggedItem, storage.Ordinal], error) {
	// 1. 选择对话存储，确认 Session 属于对话。
	if request.SessionID == "" {
		return storage.Page[dao.LoggedItem, storage.Ordinal]{}, ErrSessionNotFound
	}
	query, err := r.getSessionDAO(ctx, request.ConversationID, request.SessionID)
	if err != nil {
		return storage.Page[dao.LoggedItem, storage.Ordinal]{}, err
	}
	// 2. 按方向、游标和条数读取日志。
	return query.ListItems(ctx, dao.ListItemsRequest{
		ConversationID: request.ConversationID,
		SessionID:      request.SessionID,
		Order:          request.Order,
		Cursor:         request.Cursor,
		Limit:          request.Limit,
	})
}

// IsIdle 所有已打开对话是否都没有运行中的 Turn 和后台命令，也没有没结束的交互终端？
func (r *runtimeImpl) IsIdle(ctx context.Context) (bool, error) {
	// 1. 经事件循环取得运行对话列表。
	request := &runningConversationsRequested{reply: make(chan []*runtimeConversation, 1)}
	select {
	case r.requests <- request:
	case <-r.stopped:
		return false, ErrRuntimeStopped
	case <-ctx.Done():
		return false, ctx.Err()
	}
	// 2. 逐个询问对话，任一对话忙碌时返回 false。
	for _, running := range <-request.reply {
		if running.isBusy(ctx) {
			return false, nil
		}
	}
	// 3. 对话都空闲后，还有没结束的交互终端时返回 false。
	if r.interactiveTerminals.IsBusy() {
		return false, nil
	}
	// 4. 检查查询期间上下文是否结束，再返回空闲。
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return true, nil
}

// getRunningConversation 经事件循环查找尚未退出的对话实例。
func (r *runtimeImpl) getRunningConversation(ctx context.Context, id defs.ConversationID) (*runtimeConversation, error) {
	// 1. 提交查找请求，返回运行实例或错误。
	request := &runningConversationRequested{
		conversationID: id,
		reply:          make(chan conversationReply, 1),
	}
	result := r.requestConversation(ctx, request, request.reply)
	return result.runningConversation, result.err
}

// requestConversation 向 Runtime 事件循环提交请求并等待回复。
func (r *runtimeImpl) requestConversation(ctx context.Context, request runtimeRequest, reply chan conversationReply) conversationReply {
	// 1. 提交请求；Runtime 已停止或提交前上下文结束时返回对应错误。
	select {
	case r.requests <- request:
	case <-r.stopped:
		return conversationReply{err: ErrRuntimeStopped}
	case <-ctx.Done():
		return conversationReply{err: ctx.Err()}
	}
	// 2. 等待事件循环回复。
	return <-reply
}

// handleRunningConversationRequested 查找已打开的 Conversation，并把查询结果发给请求方。
func (r *runtimeImpl) handleRunningConversationRequested(request *runningConversationRequested) {
	// 1. 查运行表并检查实例是否退出，未打开或已退出时回复 ErrConversationNotOpen。
	if running := r.runningConversations[request.conversationID]; running != nil && !running.isStopped() {
		request.reply <- conversationReply{runningConversation: running}
		return
	}
	request.reply <- conversationReply{err: ErrConversationNotOpen}
}

// openConversation 按记录和当前定义装配对话，并登记运行实例。
func (r *runtimeImpl) openConversation(ctx context.Context, record defs.Conversation, storedSettings defs.ExecutorSettings,
	environment []string, isSettingsChanged bool) conversationReply {
	// 1. 读取当前定义，选择对话存储，按记录设置、原存储设置和客户端环境装配实例。
	definitions := r.definitions.Load()
	query, mutation, unsavedStore := r.getConversationDAO(record.ID)
	opt := &conversation.ConversationOpt{
		DetachedConversations: r.query,
		SessionTokenSecret:    r.opt.SessionTokenSecret,
		ServerURL:             r.opt.ServerURL,
		DataDirectory:         r.opt.DataDirectory,
		ModelClient:           r.opt.ModelClient,
		Query:                 query,
		Mutation:              mutation,
		Definitions:           definitions.conversationDefinitions,
		Environment:           environment,
		MaxImageBytes:         r.opt.MaxImageBytes,
	}
	instance, err := conversation.GetConversation(ctx, record, storedSettings, opt)
	if err != nil {
		return conversationReply{err: err}
	}
	// 2. 设置有变更时取出补齐后的设置，随实例交给事件循环保存并启动。
	var executorSettings *defs.ExecutorSettings
	if isSettingsChanged {
		settings := instance.GetExecutorSettings()
		executorSettings = &settings
	}
	return r.startConversation(ctx, instance, unsavedStore, executorSettings, nil)
}

// startConversation 登记并启动已装配实例。
func (r *runtimeImpl) startConversation(ctx context.Context, instance conversation.Conversation, unsavedStore *unsavedConversationStore,
	executorSettings *defs.ExecutorSettings, rootCreated chan<- error) conversationReply {
	// 1. 提交实例、内存库和待保存的 Executor 设置。
	request := &conversationStartRequested{
		rootCreated:      rootCreated,
		instance:         instance,
		unsavedStore:     unsavedStore,
		executorSettings: executorSettings,
		reply:            make(chan conversationReply, 1),
	}
	// 2. 等待登记结果；失败时用已取消上下文运行实例，关闭它创建的工作区。
	result := r.requestConversation(ctx, request, request.reply)
	if result.err != nil {
		canceledCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		cancel()
		_ = instance.Run(canceledCtx, nil)
	}
	return result
}

// handleConversationStartRequested 登记对话记录和存储，启动实例并回复。
func (r *runtimeImpl) handleConversationStartRequested(ctx context.Context, request *conversationStartRequested) {
	// 1. 同一对话已有尚未退出实例时回复该实例和 errConversationAlreadyOpen。
	conversationID := request.instance.GetID()
	if registered := r.runningConversations[conversationID]; registered != nil && !registered.isStopped() {
		request.reply <- conversationReply{
			runningConversation: registered,
			err:                 errConversationAlreadyOpen,
		}
		return
	}
	// 2. 从内存库或共享库读取最新对话记录，不存在时返回 ErrConversationNotFound。
	query, mutation := r.query, r.mutation
	if request.unsavedStore != nil {
		query, mutation = request.unsavedStore.query, request.unsavedStore.mutation
	}
	record, found, err := query.GetConversation(ctx, conversationID)
	if err != nil {
		request.reply <- conversationReply{err: fmt.Errorf("get Conversation %s record: %w", conversationID, err)}
		return
	}
	if !found {
		request.reply <- conversationReply{err: fmt.Errorf("%w: %s", ErrConversationNotFound, conversationID)}
		return
	}
	// 3. 创建对话运行记录，有待更新的 Executor 设置时先保存。
	runCtx, cancel := context.WithCancel(ctx)
	running := newRuntimeConversation(
		request.instance, cancel, record, query, mutation, r.definitions.Load(), request.unsavedStore, r.opt.UnsavedConversationIdleTimeout, r.opt.SavedConversationIdleTimeout, r.runningChanged,
	)
	running.runtime, running.rootCreated = r, request.rootCreated
	if request.executorSettings != nil {
		record.ExecutorSettings = *request.executorSettings
		if err := running.saveRecord(ctx, record); err != nil {
			cancel()
			request.reply <- conversationReply{err: fmt.Errorf("set Conversation %s executor settings: %w", conversationID, err)}
			return
		}
	}
	// 4. 登记内存库和运行实例，启动对话任务；任务退出后通知 Runtime 移除实例。
	if request.unsavedStore != nil {
		r.unsavedConversationStores.Store(conversationID, request.unsavedStore)
	}
	r.runningConversations[conversationID] = running
	signalChanged(r.runningChanged)
	telemetry.AddActiveConversations(ctx, 1)
	record = running.record
	r.tasks.Go(func() {
		defer telemetry.AddActiveConversations(ctx, -1)
		running.Run(runCtx)
		cancel()
		select {
		case r.requests <- &conversationStopped{runningConversation: running}:
		case <-ctx.Done():
		}
	})
	// 5. 回复登记后的记录，标题按长度上限截取。
	record.Title = defs.TruncateConversationTitle(record.Title)
	request.reply <- conversationReply{
		runningConversation: running,
		record:              record,
	}
}

// openUnsavedConversationStore 打开新对话的内存库并创建 DAO。
func (r *runtimeImpl) openUnsavedConversationStore(isEphemeral bool) (*unsavedConversationStore, error) {
	// 1. 打开独立 sqlite 内存库。
	database, err := storagesqlite.OpenDatabase(storagesqlite.NewMemoryDatabaseOpt(dao.RecordNamespaces()...))
	if err != nil {
		return nil, fmt.Errorf("open unsaved conversation database: %w", err)
	}
	// 2. 临时对话全部读写内存库；普通对话暂存 metadata、Session 和对话索引，其余直接读写共享库。
	store := &unsavedConversationStore{database: database}
	var records storage.RecordStorage = database.Record()
	var logs storage.LogStorage = database.Log()
	if !isEphemeral {
		store.stagedLogs = storage.NewStagedLogStorage(database.Log(), r.opt.Logs, dao.MetadataStreamID)
		store.stagedRecords = storage.NewStagedRecordStorage(database.Record(), r.opt.Records, dao.SessionNamespace, dao.ConversationNamespace)
		logs, records = store.stagedLogs, store.stagedRecords
	}
	// 3. 创建 DAO，失败时关闭内存库并合并错误。
	if store.query, store.mutation, err = dao.NewDAO(dao.NewDAOOpt(records, logs, database.Log())); err != nil {
		return nil, errors.Join(fmt.Errorf("create unsaved conversation DAO: %w", err), database.Close())
	}
	return store, nil
}

// handleDefinitionsChangeRequested 替换当前定义并回复运行对话列表。
func (r *runtimeImpl) handleDefinitionsChangeRequested(request *definitionsChangeRequested) {
	// 1. 保存新定义，复制运行表中的实例供调用方更新。
	r.envdConnections.SetEnvdConnections(request.envdConfigs)
	request.definitions.conversationDefinitions.Revision = r.definitions.Load().conversationDefinitions.Revision + 1
	r.definitions.Store(request.definitions)
	request.reply <- slices.Collect(maps.Values(r.runningConversations))
}

// handleConversationStopped 移除已退出实例，丢弃它仍登记的内存库。
func (r *runtimeImpl) handleConversationStopped(ctx context.Context, request *conversationStopped) {
	// 1. 比较退出实例与运行表；对话已重新打开时保留新实例。
	stopped := request.runningConversation
	id := stopped.conversation.GetID()
	if r.runningConversations[id] != stopped {
		return
	}
	// 2. 移除旧实例并关闭仍登记的内存库。
	delete(r.runningConversations, id)
	signalChanged(r.runningChanged)
	r.discardUnsavedConversationStore(ctx, id)
}

// saveConversation 将普通新对话搬到共享库，再建项目；搬完后项目报错也不撤销对话。
func (r *runtimeImpl) saveConversation(ctx context.Context, conversationID defs.ConversationID) (isPersisted bool, err error) {
	// 1. 已保存或临时对话直接返回。
	store, found := r.unsavedConversationStores.Load(conversationID)
	if !found || store.stagedLogs == nil {
		return false, nil
	}
	// 2. 不随请求取消，先搬 metadata，再按 Session、对话顺序搬索引；失败时保留内存库供下次重试。
	ctx = context.WithoutCancel(ctx)
	if err := store.stagedLogs.Persist(ctx); err != nil {
		return false, fmt.Errorf("save Conversation %s: %w", conversationID, err)
	}
	if err := store.stagedRecords.Persist(ctx); err != nil {
		return false, fmt.Errorf("save Conversation %s: %w", conversationID, err)
	}
	// 3. 读取实际搬入共享库的对话位置，项目成功后移除内存库登记。
	record, err := r.getSavedConversation(ctx, conversationID)
	if err != nil {
		return true, err
	}
	if _, err := r.mutation.GetOrCreateProject(ctx, record.ExecutorSettings.GetConversationWorkLocation()); err != nil {
		return true, err
	}
	r.discardUnsavedConversationStore(ctx, conversationID)
	return true, nil
}

// saveExternalRootBinding 保存新建外部根会话的首次绑定。对话索引最后提交，失败时撤销已搬入共享库的根 Session 和 metadata。
func (r *runtimeImpl) saveExternalRootBinding(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) error {
	isPersisted, err := r.saveConversation(ctx, conversationID)
	if err == nil || isPersisted {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	if cleanupErr := r.mutation.DeleteSession(ctx, conversationID, sessionID); cleanupErr != nil {
		return errors.Join(err, cleanupErr)
	}
	return errors.Join(err, r.opt.Logs.Delete(ctx, storage.StreamPath(conversationID), dao.MetadataStreamID))
}

// discardUnsavedConversationStore 丢弃对话的内存库。
func (r *runtimeImpl) discardUnsavedConversationStore(ctx context.Context, conversationID defs.ConversationID) {
	// 1. 取出并移除登记，不存在时返回。
	store, found := r.unsavedConversationStores.LoadAndDelete(conversationID)
	if !found {
		return
	}
	// 2. 关闭内存库，失败只记 Warn。
	if err := store.database.Close(); err != nil {
		logCtx := defs.ContextWithSessionCtxMeta(ctx, defs.SessionCtxMeta{ConversationID: conversationID})
		telemetry.GetLogger(logCtx).Warn("close unsaved conversation database failed", "error", err)
	}
}

// handleRunningConversationsRequested 回复运行中或正在退出的对话列表。
func (r *runtimeImpl) handleRunningConversationsRequested(request *runningConversationsRequested) {
	// 1. 复制运行表的实例列表并回复。
	request.reply <- slices.Collect(maps.Values(r.runningConversations))
}

// getSessionConversation 为详情和换模型取得实例，只有外部目标需要触发冷恢复。
func (r *runtimeImpl) getSessionConversation(ctx context.Context, conversationID defs.ConversationID, id defs.SessionID) (*runtimeConversation, error) {
	running, err := r.getRunningConversation(ctx, conversationID)
	if !errors.Is(err, ErrConversationNotOpen) {
		return running, err
	}
	record, lookupErr := r.GetSession(ctx, conversationID, id)
	if lookupErr != nil && !errors.Is(lookupErr, ErrSessionNotFound) {
		return nil, lookupErr
	}
	if lookupErr != nil || record.External == nil {
		return nil, err
	}
	return r.getOrOpenConversation(ctx, &OpenConversationRequest{ConversationID: record.ConversationID})
}

// getSessionDAO 在完整历史读取前选择目标 Session 的历史库；外部首次回放失败直接返回后端原因。
func (r *runtimeImpl) getSessionDAO(ctx context.Context, conversationID defs.ConversationID, id defs.SessionID) (dao.Query, error) {
	if id == "" {
		query, _, _ := r.getConversationDAO(conversationID)
		return query, nil
	}
	record, err := r.GetSession(ctx, conversationID, id)
	if err != nil {
		return nil, err
	}
	if record.External == nil && record.AgentHandoff == nil {
		query, _, _ := r.getConversationDAO(conversationID)
		return query, nil
	}
	running, err := r.getOrOpenConversation(ctx, &OpenConversationRequest{ConversationID: record.ConversationID})
	if err != nil {
		return nil, err
	}
	query, _, err := running.conversation.GetSessionHistoryDAO(ctx, id, true)
	return query, err
}

// getConversationDAO 返回对话使用的 DAO 及仍登记的内存库。
func (r *runtimeImpl) getConversationDAO(conversationID defs.ConversationID) (dao.Query, dao.Mutation, *unsavedConversationStore) {
	// 1. 有内存库登记时返回独立 DAO，否则返回共享 DAO 和空内存库。
	if store, found := r.unsavedConversationStores.Load(conversationID); found {
		return store.query, store.mutation, store
	}
	return r.query, r.mutation, nil
}

// getSavedConversation 从共享库读取已保存对话。
func (r *runtimeImpl) getSavedConversation(ctx context.Context, conversationID defs.ConversationID) (defs.Conversation, error) {
	// 1. 查询共享库，临时、未保存或不存在的对话返回 ErrConversationNotFound。
	record, found, err := r.query.GetConversation(ctx, conversationID)
	if err != nil {
		return defs.Conversation{}, err
	}
	if !found {
		return defs.Conversation{}, fmt.Errorf("%w: %s", ErrConversationNotFound, conversationID)
	}
	return record, nil
}

// GetSession 读取属于指定对话的 Session 记录。
func (r *runtimeImpl) GetSession(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) (defs.Session, error) {
	// 1. 选择对话存储并查询 Session；不属于该对话时返回 ErrSessionNotFound。
	query, _, _ := r.getConversationDAO(conversationID)
	record, found, err := query.GetSession(ctx, conversationID, sessionID)
	if err != nil {
		return defs.Session{}, err
	}
	if !found {
		return defs.Session{}, fmt.Errorf("%w: Session %s in Conversation %s", ErrSessionNotFound, sessionID, conversationID)
	}
	return record, nil
}

// SteerInput 将排队用户输入移入指定轮。
func (r *runtimeImpl) SteerInput(ctx context.Context, request *SteerInputRequest) error {
	// 1. 取得运行对话。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return err
	}
	// 2. 将操作交给对话根 Session。
	return running.conversation.SteerInput(ctx, request.ItemID, request.TurnID)
}

// InterruptTurnWithInput 置顶排队用户输入并取消指定轮。
func (r *runtimeImpl) InterruptTurnWithInput(ctx context.Context, request *InterruptTurnWithInputRequest) error {
	// 1. 取得运行对话。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return err
	}
	// 2. 将操作交给对话根 Session。
	return running.conversation.InterruptTurnWithInput(ctx, request.TurnID, request.ItemID)
}

// WithdrawInput 取走完整待处理用户输入组。
func (r *runtimeImpl) WithdrawInput(ctx context.Context, request *WithdrawInputRequest) ([]*defs.Item, error) {
	// 1. 取得运行对话。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return nil, err
	}
	// 2. 将操作交给对话根 Session。
	return running.conversation.WithdrawInput(ctx, request.ItemID)
}

// AppendContextItems 把注入的 Item 交给对话根 Session。
func (r *runtimeImpl) AppendContextItems(ctx context.Context, request *AppendContextItemsRequest) (err error) {
	// 1. 取得运行对话。
	running, err := r.getRunningConversation(ctx, request.ConversationID)
	if err != nil {
		return err
	}
	// 2. 将 Item 交给对话根 Session。
	return running.conversation.AppendContextItems(ctx, request.Items)
}

// GetCollaborationConversation 复用显式打开和冷开历史的装配路径。
func (r *runtimeImpl) GetCollaborationConversation(ctx context.Context, id defs.ConversationID) (conversation.Conversation, error) {
	run, err := r.getOrOpenConversation(ctx, &OpenConversationRequest{ConversationID: id})
	if err != nil {
		return nil, err
	}
	return run.conversation, nil
}

func (r *runtimeImpl) UpdateSession(ctx context.Context, cid defs.ConversationID, id defs.SessionID, params conversation.SessionUpdate) (defs.Session, error) {
	run, err := r.getOrOpenConversation(ctx, &OpenConversationRequest{ConversationID: cid})
	if err != nil {
		return defs.Session{}, err
	}
	record, err := run.conversation.UpdateSession(ctx, id, params)
	if err == nil {
		_ = run.sendRequest(ctx, &sessionRecordReplaceRequested{record: record})
	}
	return record, err
}

// Exec 使用当前对话可用的 Executor 与工作目录。独立调用按 Executor 定义开工作区。
func (r *runtimeImpl) Exec(ctx context.Context, p *ExecutorExecRequest) (ExecutorExecResult, error) {
	var result ExecutorExecResult
	if p.Command == "" || p.ExecutorID == "" {
		return result, errors.New("executor/exec requires executor_id and command")
	}
	// 1. 借用或创建所选 Executor 的工作区。
	ws, ctx, release, err := r.borrowExecutorWorkspace(ctx, p.ConversationID, p.ExecutorID)
	if err != nil {
		return result, err
	}
	defer release()
	// 2. 按目标工作区解析目录并启动指定程序。
	directory := workspace.GetWorkspaceAbsolutePath(ws, ws.GetRootDirectory(), p.Cwd)
	var stdout, stderr bytes.Buffer
	proc, err := ws.StartProcess(ctx, &workspace.ProcessRequest{
		Program:   p.Command,
		Args:      p.Args,
		Directory: directory,
		Stdout:    &stdout,
		Stderr:    &stderr,
	})
	if err != nil {
		return result, err
	}
	code, err := waitRequestProcess(ctx, proc)
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return ExecutorExecResult{ExitCode: code, Stdout: stdout.String(), Stderr: stderr.String()}, err
}

// CopyExecutorFile 取得来源和目标工作区，并复制一个文件。
func (r *runtimeImpl) CopyExecutorFile(ctx context.Context, p *ExecutorCopyFileRequest, progress func(int64, int64)) (workspace.FileCopyResult, error) {
	// 1. 取得两端工作区，复制结束后解除借用。
	source, ctx, releaseSource, err := r.borrowExecutorWorkspace(ctx, p.ConversationID, p.SourceExecutor)
	if err != nil {
		return workspace.FileCopyResult{}, err
	}
	defer releaseSource()
	target, ctx, releaseTarget, err := r.borrowExecutorWorkspace(ctx, p.ConversationID, p.TargetExecutor)
	if err != nil {
		return workspace.FileCopyResult{}, err
	}
	defer releaseTarget()
	// 2. 按命令行路径规则流式复制。
	return workspace.CopyRegularFile(ctx, source, p.SourcePath, target, p.TargetPath, workspace.FileCopyOpt{
		CommandPaths: true, SameExecutor: p.SourceExecutor == p.TargetExecutor,
		Cwd: p.Cwd, Overwrite: p.Overwrite, Progress: progress,
	})
}

// borrowExecutorWorkspace 借用对话工作区，或按 Runtime 配置创建独立工作区。
func (r *runtimeImpl) borrowExecutorWorkspace(ctx context.Context, conversationID defs.ConversationID, executorID string) (workspace.Workspace, context.Context, func(), error) {
	// 1. 对话调用使用其已装配的工作区。
	if conversationID != "" {
		run, err := r.getOrOpenConversation(ctx, &OpenConversationRequest{ConversationID: conversationID})
		if err != nil {
			return nil, ctx, nil, err
		}
		return run.conversation.BorrowExecutorWorkspace(ctx, executorID, false)
	}
	// 2. 独立调用按 Executor 定义创建本次工作区。
	executors, err := r.definitions.Load().conversationDefinitions.Executors.GetExecutors(ctx, "")
	if err != nil {
		return nil, ctx, nil, err
	}
	index := slices.IndexFunc(executors, func(e executor.Executor) bool { return e.GetDefinition().ID == executorID })
	if index < 0 {
		return nil, ctx, nil, fmt.Errorf("unavailable executor %q", executorID)
	}
	selected := executors[index]
	work, err := selected.NewWorkspace(ctx, &executor.NewWorkspaceRequest{RootDirectory: selected.GetDefinition().WorkspaceDirectory})
	if err != nil {
		return nil, ctx, nil, err
	}
	return work, ctx, func() { _ = work.Close() }, nil
}

// SetSessionAgent 在所属对话中切换单个会话，外部模型作为启动选项传入。
func (r *runtimeImpl) SetSessionAgent(ctx context.Context, request *SetSessionAgentRequest) (defs.Session, error) {
	running, err := r.getSessionConversation(ctx, request.ConversationID, request.SessionID)
	if err != nil {
		return defs.Session{}, err
	}
	p := conversation.SetSessionAgentRequest(*request)
	if p.AgentName == p.Model.Ref.ProviderID {
		resolved := resolveCreateModel(CreateConversationRequest{AgentName: p.AgentName, Model: p.Model, InitialOptions: p.InitialOptions}, r.definitions.Load().conversationDefinitions.Agents)
		p.Model, p.InitialOptions = resolved.Model, resolved.InitialOptions
	}
	return running.conversation.SetSessionAgent(ctx, &p)
}

func (r *runtimeImpl) GetEnvdConnections() envdlink.EnvdConnections { return r.envdConnections }
